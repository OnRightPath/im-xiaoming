// Package search maintains a disposable, tenant-local index on demand.
package search

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/pkg/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	chunkLength = 512
	chunkStride = 448
)

type Hit struct {
	Thread   string `json:"threadId"`
	Turn     string `json:"turnId"`
	Snippet  string `json:"snippet"`
	Semantic bool   `json:"semantic"`
	Revision uint64 `json:"-"`
	score    float64
}
type Index struct {
	db    *sql.DB
	state *projection.TenantState
	Seq   uint64
}

func Open(ctx context.Context, root string, uid int64, state *projection.TenantState) (*Index, error) {
	path := filepath.Join(root, "tenants", fmt.Sprintf("u%d", uid), "search.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn, absPath, err := sqliteutil.FileDSN(path, "busy_timeout(3000)")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := sqliteutil.VerifyDatabasePath(db, absPath); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify search db path u%d: %w", uid, err)
	}
	idx := &Index{db: db, state: state}
	if err = idx.sync(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return idx, nil
}

func (i *Index) Close() { i.db.Close() }

// A single write transaction serializes readers catching up on the same
// tenant. Advance the watermark only after every changed message is indexed.
func (i *Index) sync(ctx context.Context) error {
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 0 {
		// The original index stored lower-case text without thread IDs. Keep
		// matching embedding hashes across the one-time rebuild.
		_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS docs; DROP TABLE IF EXISTS body;
            DROP TABLE IF EXISTS watermark;
            CREATE TABLE watermark(singleton INTEGER PRIMARY KEY,seq INTEGER);
            CREATE TABLE docs(n INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT UNIQUE,thread TEXT,revision INTEGER,hash BLOB,parts INTEGER);
            CREATE VIRTUAL TABLE body USING fts5(text,tokenize='trigram');
            CREATE TABLE IF NOT EXISTS vectors(id TEXT,hash BLOB,model TEXT,part INTEGER,v BLOB,PRIMARY KEY(id,model,part));
            PRAGMA user_version=1;`)
		if err != nil {
			return err
		}
	}
	var previous uint64
	if err = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0) FROM watermark").Scan(&previous); err != nil {
		return err
	}
	changes := i.state.SearchSince(previous)
	i.Seq = changes.Seq
	if changes.LiveIDs != nil {
		rows, err := tx.QueryContext(ctx, "SELECT id FROM docs")
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if !changes.LiveIDs[id] {
				stale = append(stale, id)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range stale {
			if err := removeDoc(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	err = changes.Visit(ctx, func(d projection.SearchDocument) error {
		if d.Text == "" {
			return removeDoc(ctx, tx, d.ID)
		}
		hash := sha256.Sum256([]byte(d.Text))
		parts := 1 + (max(0, utf8.RuneCountInString(d.Text)-chunkLength)+chunkStride-1)/chunkStride
		var n int64
		err := tx.QueryRowContext(ctx, `INSERT INTO docs(id,thread,revision,hash,parts) VALUES(?,?,?,?,?)
            ON CONFLICT(id) DO UPDATE SET thread=excluded.thread,revision=excluded.revision,hash=excluded.hash,parts=excluded.parts
            RETURNING n`, d.ID, d.Thread, d.Revision, hash[:], parts).Scan(&n)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM vectors WHERE id=? AND hash<>?", d.ID, hash[:]); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO body(rowid,text) VALUES(?,?)", n, d.Text)
		return err
	})
	if err != nil {
		return err
	}
	if version == 0 {
		if _, err = tx.ExecContext(ctx, "DELETE FROM vectors WHERE NOT EXISTS (SELECT 1 FROM docs WHERE docs.id=vectors.id AND docs.hash=vectors.hash)"); err != nil {
			return err
		}
	}
	if previous != changes.Seq {
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO watermark VALUES(1,?)", changes.Seq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func removeDoc(ctx context.Context, tx *sql.Tx, id string) error {
	for _, q := range []string{"DELETE FROM body WHERE rowid=(SELECT n FROM docs WHERE id=?)", "DELETE FROM vectors WHERE id=?", "DELETE FROM docs WHERE id=?"} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

func snippet(text string, pos int) string {
	start := max(0, pos-32)
	end := start + 140
	first := 0
	chars := 0
	for offset := range text {
		if chars == start {
			first = offset
		}
		if chars == end {
			text = text[:offset]
			break
		}
		chars++
	}
	return strings.Join(strings.Fields(strings.Clone(text[first:])), " ")
}

func (i *Index) Lexical(ctx context.Context, query string) ([]Hit, error) {
	return i.lexical(ctx, query, nil, 0)
}

func (i *Index) LexicalThreads(ctx context.Context, query string, inScope func(string) bool, limit int) ([]Hit, error) {
	if limit <= 0 {
		return nil, nil
	}
	return i.lexical(ctx, query, inScope, limit)
}

func (i *Index) lexical(ctx context.Context, query string, inScope func(string) bool, limit int) ([]Hit, error) {
	terms := strings.Fields(strings.ToLower(query))
	var match []string
	for _, term := range terms {
		if utf8.RuneCountInString(term) >= 3 {
			match = append(match, `"`+strings.ReplaceAll(term, `"`, `""`)+`"`)
		}
	}
	sqlText := "SELECT n,id,thread,revision FROM docs"
	var args []any
	if len(match) > 0 {
		sqlText += " JOIN body ON docs.n=body.rowid WHERE body MATCH ? ORDER BY rank,docs.id"
		args = append(args, strings.Join(match, " AND "))
	} else {
		sqlText += " ORDER BY docs.id"
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	body, err := tx.PrepareContext(ctx, "SELECT text FROM body WHERE rowid=?")
	if err != nil {
		return nil, err
	}
	defer body.Close()
	rows, err := tx.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := make(map[string]bool)
	var hits []Hit
next:
	for rows.Next() {
		var rowID int64
		var hit Hit
		if err := rows.Scan(&rowID, &hit.Turn, &hit.Thread, &hit.Revision); err != nil {
			return nil, err
		}
		if seen[hit.Thread] || (inScope != nil && !inScope(hit.Thread)) {
			continue
		}
		if limit > 0 && !i.state.SearchCurrent(hit.Thread, hit.Turn, hit.Revision, false) {
			continue
		}
		var original string
		if err := body.QueryRowContext(ctx, rowID).Scan(&original); err != nil {
			return nil, err
		}
		text := strings.ToLower(original)
		pos := len(text)
		for _, term := range terms {
			offset := strings.Index(text, term)
			if offset < 0 {
				continue next
			}
			pos = min(pos, offset)
		}
		hit.Snippet = snippet(original, utf8.RuneCountInString(text[:pos]))
		hits = append(hits, hit)
		if limit > 0 {
			seen[hit.Thread] = true
			if len(hits) == limit {
				break
			}
		}
	}
	return hits, rows.Err()
}

type EmbedFunc func(context.Context, []string) ([][]float32, error)
type chunk struct {
	doc  projection.SearchDocument
	part int
	text string
	hash [32]byte
}

// Release the SQL cursor before reading or writing vectors, or waiting for
// the embedder. Background passes skip messages whose vectors are complete.
func (i *Index) semanticPage(ctx context.Context, after int64, pendingOnly bool) ([]projection.SearchDocument, int64, error) {
	q := `SELECT n,docs.id,thread,revision,body.text FROM docs JOIN body ON body.rowid=docs.n WHERE n>?`
	args := []any{after}
	if pendingOnly {
		q += ` AND parts>(SELECT count(*) FROM vectors WHERE id=docs.id AND hash=docs.hash AND model=?)`
		args = append(args, embedding.Model)
	}
	rows, err := i.db.QueryContext(ctx, q+" ORDER BY n LIMIT 32", args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var docs []projection.SearchDocument
	for rows.Next() {
		var d projection.SearchDocument
		if err := rows.Scan(&after, &d.ID, &d.Thread, &d.Revision, &d.Text); err != nil {
			return nil, 0, err
		}
		docs = append(docs, d)
	}
	return docs, after, rows.Err()
}

// An empty query runs the background pass. Interactive searches only read cached vectors.
func (i *Index) Semantic(ctx context.Context, q string, allowed func(projection.SearchDocument) bool, embed EmbedFunc) ([]Hit, bool, error) {
	var query [][]float32
	var err error
	if q != "" {
		query, err = embed(ctx, []string{q})
		if err != nil {
			return nil, false, err
		}
	}
	current := func(d projection.SearchDocument) bool {
		return i.state.SearchCurrent(d.Thread, d.ID, d.Revision, true) && allowed(d)
	}
	var pending []chunk
	best := map[string]Hit{}
	score := func(c chunk, v []float32) {
		if q == "" {
			return
		}
		var dot float64
		for j, x := range v {
			dot += float64(x) * float64(query[0][j])
		}
		if dot >= 0.45 && dot > best[c.doc.ID].score {
			best[c.doc.ID] = Hit{Thread: c.doc.Thread, Turn: c.doc.ID, Revision: c.doc.Revision, Snippet: snippet(c.text, 0), Semantic: true, score: dot}
		}
	}
	partial := false
	flush := func(batch []chunk) error {
		var texts []string
		var valid []chunk
		for _, c := range batch {
			if current(c.doc) {
				texts = append(texts, c.text)
				valid = append(valid, c)
			}
		}
		if len(valid) == 0 {
			return nil
		}
		vs, e := embed(ctx, texts)
		if e != nil {
			return e
		}
		for j, c := range valid {
			b := make([]byte, embedding.Dimensions*4)
			for k, x := range vs[j] {
				binary.LittleEndian.PutUint32(b[k*4:], math.Float32bits(x))
			}
			_, e = i.db.ExecContext(ctx, "INSERT OR REPLACE INTO vectors SELECT id,hash,?,?,? FROM docs WHERE id=? AND hash=?", embedding.Model, c.part, b, c.doc.ID, c.hash[:])
			if e != nil {
				return e
			}

		}
		return nil
	}
	var after int64
	for {
		docs, next, err := i.semanticPage(ctx, after, q == "")
		if err != nil {
			return nil, false, err
		}
		if len(docs) == 0 {
			break
		}
		after = next
		for _, d := range docs {
			id := d.ID
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			if !current(d) {
				continue
			}
			hash := sha256.Sum256([]byte(d.Text))
			sqlText := "SELECT part,v FROM vectors WHERE id=? AND hash=? AND model=?"
			if q == "" {
				sqlText = "SELECT part,NULL FROM vectors WHERE id=? AND hash=? AND model=?"
			}
			rows, e := i.db.QueryContext(ctx, sqlText, id, hash[:], embedding.Model)
			if e != nil {
				return nil, false, e
			}
			cached := map[int][]byte{}
			for rows.Next() {
				var part int
				var b []byte
				if e = rows.Scan(&part, &b); e != nil {
					rows.Close()
					return nil, false, e
				}
				cached[part] = b
			}
			if e = rows.Err(); e != nil {
				return nil, false, e
			}
			text := []rune(d.Text)
			for start := 0; start < len(text); start += chunkStride {
				end := min(start+chunkLength, len(text))
				c := chunk{d, start, string(text[start:end]), hash}
				if b, ok := cached[start]; ok && q == "" {
				} else if len(b) == embedding.Dimensions*4 {
					v := make([]float32, embedding.Dimensions)
					for j := range v {
						v[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[j*4:]))
					}
					score(c, v)
				} else if q != "" {
					partial = true
				} else {
					pending = append(pending, c)
					if len(pending) == 10 {
						if err := flush(pending); err != nil {
							return nil, true, err
						}
						clear(pending)
						pending = pending[:0]
					}
				}
				if end == len(text) {
					break
				}
			}
		}
	}
	if len(pending) > 0 {
		if err := flush(pending); err != nil {
			return nil, true, err
		}
	}
	hits := make([]Hit, 0, len(best))
	for _, h := range best {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(a, b int) bool { return hits[a].score > hits[b].score })
	return hits, partial, nil
}
