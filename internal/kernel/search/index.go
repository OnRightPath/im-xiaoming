// Package search maintains a disposable, tenant-local index on demand.
package search

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/projection"
	_ "modernc.org/sqlite"
)

type Hit struct {
	Thread   string `json:"threadId"`
	Turn     string `json:"turnId"`
	Snippet  string `json:"snippet"`
	Semantic bool   `json:"semantic"`
	score    float64
}
type Index struct {
	db   *sql.DB
	docs map[string]projection.SearchDocument
}

func Open(ctx context.Context, root string, uid int64, docs []projection.SearchDocument, seq uint64) (*Index, error) {
	path, err := filepath.Abs(filepath.Join(root, "tenants", fmt.Sprintf("u%d", uid), "search.db"))
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(3000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	idx := &Index{db, make(map[string]projection.SearchDocument, len(docs))}
	for _, d := range docs {
		idx.docs[d.ID] = d
	}
	if err = idx.sync(ctx, seq); err != nil {
		db.Close()
		return nil, err
	}
	return idx, nil
}

func (i *Index) Close() { i.db.Close() }

func (i *Index) sync(ctx context.Context, seq uint64) error {
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS watermark(singleton INTEGER PRIMARY KEY, seq INTEGER);
 CREATE TABLE IF NOT EXISTS docs(id TEXT PRIMARY KEY,hash BLOB);
 CREATE VIRTUAL TABLE IF NOT EXISTS body USING fts5(text,tokenize='trigram');
 CREATE TABLE IF NOT EXISTS vectors(id TEXT,hash BLOB,model TEXT,part INTEGER,v BLOB,PRIMARY KEY(id,model,part));`)
	if err != nil {
		return err
	}
	var previous uint64
	if err = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0) FROM watermark").Scan(&previous); err != nil {
		return err
	}
	if seq > 0 && previous == seq {
		return tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, "SELECT rowid,id,hash FROM docs")
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	stale := map[string]int64{}
	for rows.Next() {
		var id, h string
		var n int64
		if err = rows.Scan(&n, &id, &h); err != nil {
			rows.Close()
			return err
		}
		d, ok := i.docs[id]
		sum := sha256.Sum256([]byte(d.Text))
		if ok && string(sum[:]) == h {
			keep[id] = true
		} else {
			stale[id] = n
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for id, n := range stale {
		if _, err = tx.ExecContext(ctx, "DELETE FROM body WHERE rowid=?", n); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM vectors WHERE id=?", id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM docs WHERE id=?", id); err != nil {
			return err
		}
	}
	for id, d := range i.docs {
		if keep[id] {
			continue
		}
		sum := sha256.Sum256([]byte(d.Text))
		r, e := tx.ExecContext(ctx, "INSERT INTO docs VALUES(?,?)", id, sum[:])
		if e != nil {
			return e
		}
		n, e := r.LastInsertId()
		if e != nil {
			return e
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO body(rowid,text) VALUES(?,?)", n, strings.ToLower(d.Text)); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO watermark VALUES(1,?)", seq); err != nil {
		return err
	}
	return tx.Commit()
}

func snippet(text string, pos int) string {
	if pos < 0 {
		pos = 0
	}
	a := []rune(text)
	start := max(0, pos-32)
	return strings.Join(strings.Fields(string(a[start:min(len(a), start+140)])), " ")
}

func (i *Index) Lexical(ctx context.Context, q string) ([]Hit, error) {
	terms := strings.Fields(strings.ToLower(q))
	var match []string
	for _, t := range terms {
		if utf8.RuneCountInString(t) >= 3 {
			match = append(match, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
		}
	}
	ids := []string{}
	if len(match) > 0 {
		rows, err := i.db.QueryContext(ctx, "SELECT docs.id FROM body JOIN docs ON docs.rowid=body.rowid WHERE body MATCH ? ORDER BY rank,docs.id", strings.Join(match, " AND "))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	} else {
		for id := range i.docs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
	}
	out := []Hit{}
next:
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		d := i.docs[id]
		text := strings.ToLower(d.Text)
		pos := len(text)
		for _, t := range terms {
			p := strings.Index(text, t)
			if p < 0 {
				continue next
			}
			pos = min(pos, p)
		}
		out = append(out, Hit{d.Thread, id, snippet(d.Text, utf8.RuneCountInString(text[:pos])), false, 0})
	}
	return out, nil
}

type EmbedFunc func(context.Context, []string) ([][]float32, error)
type chunk struct {
	id   string
	part int
	text string
	hash [32]byte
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
		if dot >= 0.45 && dot > best[c.id].score {
			best[c.id] = Hit{i.docs[c.id].Thread, c.id, snippet(c.text, 0), true, dot}
		}
	}
	partial := false
	flush := func(batch []chunk) error {
		var texts []string
		var valid []chunk
		for _, c := range batch {
			if allowed(i.docs[c.id]) {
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
			_, e = i.db.ExecContext(ctx, "INSERT OR REPLACE INTO vectors SELECT id,hash,?,?,? FROM docs WHERE id=? AND hash=?", embedding.Model, c.part, b, c.id, c.hash[:])
			if e != nil {
				return e
			}

		}
		return nil
	}
	for id, d := range i.docs {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if d.LocalOnly || d.Streaming || !allowed(d) {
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
		for start := 0; start < len(text); start += 448 {
			end := min(start+512, len(text))
			c := chunk{id, start, string(text[start:end]), hash}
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
					pending = pending[:0]
				}
			}
			if end == len(text) {
				break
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
