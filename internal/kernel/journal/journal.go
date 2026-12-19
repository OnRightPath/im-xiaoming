package journal

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"im-xiaoming/internal/kernel/tenant"
)

var ErrJournalClosed = errors.New("journal engine closed")
var ErrSequenceChanged = errors.New("journal advanced since read")

const insertEventSQL = `INSERT INTO events (id, kind, workspace_id, thread_id, turn_id, actor_id, payload_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

const journalSchemaSQL = `
CREATE TABLE IF NOT EXISTS events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	workspace_id TEXT NOT NULL DEFAULT '',
	thread_id TEXT NOT NULL DEFAULT '',
	turn_id TEXT NOT NULL DEFAULT '',
	actor_id TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_thread ON events(thread_id, seq ASC);
CREATE INDEX IF NOT EXISTS idx_turn_deltas ON events(turn_id, kind, seq)
 WHERE kind IN ('turn.text_delta','turn.thought_delta');
CREATE INDEX IF NOT EXISTS idx_events_workspace ON events(workspace_id, seq ASC);
CREATE INDEX IF NOT EXISTS idx_events_kind ON events(kind, seq ASC);
CREATE INDEX IF NOT EXISTS idx_tool_events_turn ON events(turn_id, seq ASC) WHERE kind = 'turn.tool';

CREATE INDEX IF NOT EXISTS idx_episode_by_id ON events(workspace_id,json_extract(payload_json,'$.id'),seq)
 WHERE kind = 'learn.episode.changed';
CREATE INDEX IF NOT EXISTS idx_episode_by_time ON events(workspace_id,seq)
 WHERE kind = 'learn.episode.changed';
CREATE INDEX IF NOT EXISTS idx_learn_graph ON events(workspace_id,seq) WHERE kind = 'learn.graph.revised';
CREATE INDEX IF NOT EXISTS idx_practice_by_task ON events(workspace_id,json_extract(payload_json,'$.id'),seq)
 WHERE kind = 'learn.practice.changed';
CREATE INDEX IF NOT EXISTS idx_practice_by_question ON events(workspace_id,json_extract(payload_json,'$.fingerprint'),seq)
 WHERE kind = 'learn.practice.changed';
CREATE INDEX IF NOT EXISTS idx_practice_by_time ON events(workspace_id,seq)
 WHERE kind = 'learn.practice.changed';

CREATE TABLE IF NOT EXISTS agenda_results (
 run_id TEXT PRIMARY KEY,
 body TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS projection_checkpoints (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	schema_version INTEGER NOT NULL,
	seq INTEGER NOT NULL,
	state_json TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
`

// Subscription receives live strictly-ordered events appended to a tenant's Journal.
// If a consumer cannot keep up, Overflowed() becomes true and Done is closed so
// transport can explicitly signal resync instead of silently dropping events.
type Subscription struct {
	ID         uint64
	UserID     int64
	Ch         chan Event
	Done       chan struct{}
	closeOnce  sync.Once
	overflowed atomic.Bool
}

func (s *Subscription) markOverflow() {
	s.overflowed.Store(true)
	s.closeOnce.Do(func() { close(s.Done) })
}

func (s *Subscription) Close() {
	s.closeOnce.Do(func() { close(s.Done) })
}

func (s *Subscription) Overflowed() bool {
	return s.overflowed.Load()
}

// Listener receives synchronous in-process notifications in strict monotonic seq order
// while the tenant write lock is held. Listeners MUST be fast and MUST NOT call back into Append*.
type Listener func(userID int64, ev Event)

type tenantLog struct {
	db       *sql.DB
	wmu      sync.Mutex
	refs     int32 // protected by Engine.mu
	closed   bool  // protected by Engine.mu
	lastUsed atomic.Int64
}

func (t *tenantLog) touch() {
	t.lastUsed.Store(time.Now().UnixNano())
}

type openFlight struct {
	done chan struct{}
	err  error
}

// Engine manages physically isolated per-tenant Append-Only Event Journals.
// Every tenant has its own SQLite WAL journal file with strictly serialized monotonic seq,
// single-flight cold-open DDL, and reference-counted handle lifecycle for race-free idle eviction.
type Engine struct {
	legacy  legacyContext
	dataDir string

	mu        sync.RWMutex
	closed    bool
	logs      map[int64]*tenantLog
	opening   map[int64]*openFlight
	cpLocks   map[int64]*sync.Mutex
	subs      map[int64]map[uint64]*Subscription
	listeners []Listener
	nextSubID atomic.Uint64
}

func NewEngine(dataDir string) *Engine {
	return &Engine{
		dataDir: dataDir,
		legacy:  loadLegacyContext(dataDir),
		logs:    make(map[int64]*tenantLog),
		opening: make(map[int64]*openFlight),
		cpLocks: make(map[int64]*sync.Mutex),
		subs:    make(map[int64]map[uint64]*Subscription),
	}
}

// OnAppend registers an in-process projection listener invoked synchronously in seq order.
func (e *Engine) OnAppend(fn Listener) {
	e.mu.Lock()
	e.listeners = append(e.listeners, fn)
	e.mu.Unlock()
}

func sqliteFileDSN(path string, pragmas ...string) (string, string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	absPath = filepath.Clean(absPath)
	slashPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := url.URL{
		Scheme: "file",
		Path:   slashPath,
	}
	if len(pragmas) > 0 {
		q := url.Values{}
		for _, p := range pragmas {
			q.Add("_pragma", p)
		}
		u.RawQuery = q.Encode()
	}
	return u.String(), absPath, nil
}

func verifySQLiteDatabasePath(db *sql.DB, expectedPath string) error {
	rows, err := db.Query(`PRAGMA database_list`)
	if err != nil {
		return fmt.Errorf("verify sqlite database path: %w", err)
	}
	defer rows.Close()
	var actual string
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			return fmt.Errorf("scan sqlite database_list: %w", err)
		}
		if name == "main" {
			actual = file
			break
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate sqlite database_list: %w", err)
	}
	if actual == "" {
		return fmt.Errorf("sqlite main database resolved to empty path (expected %q)", expectedPath)
	}
	if sameCanonicalPath(actual, expectedPath) {
		return nil
	}
	return fmt.Errorf("sqlite database path mismatch: opened %q, expected %q", actual, expectedPath)
}

func sameCanonicalPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	return resolvePathForCompare(ca) == resolvePathForCompare(cb)
}

func resolvePathForCompare(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Clean(filepath.Join(dir, filepath.Base(p)))
	}
	return filepath.Clean(p)
}

func (e *Engine) openSQLite(userID int64) (*sql.DB, error) {
	p := filepath.Join(e.dataDir, "tenants", fmt.Sprintf("u%d", userID), "journal.db")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	dsn, absPath, err := sqliteFileDSN(p, "journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(8000)")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	if err := verifySQLiteDatabasePath(db, absPath); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify journal db path u%d: %w", userID, err)
	}
	if _, err := db.Exec(journalSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init journal schema u%d: %w", userID, err)
	}
	return db, nil
}

// acquireLog returns a reference-counted tenantLog guaranteed not to be evicted until releaseLog is called.
// Per-tenant single-flight prevents concurrent cold-open SQLITE_BUSY during DDL initialization.
func (e *Engine) acquireLog(userID int64) (*tenantLog, error) {
	if userID <= 0 {
		return nil, tenant.ErrUnauthenticated
	}
	for {
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return nil, ErrJournalClosed
		}
		if tl, ok := e.logs[userID]; ok && !tl.closed {
			tl.refs++
			tl.touch()
			e.mu.Unlock()
			return tl, nil
		}
		if fl, ok := e.opening[userID]; ok {
			e.mu.Unlock()
			<-fl.done
			if fl.err != nil {
				return nil, fl.err
			}
			continue
		}
		fl := &openFlight{done: make(chan struct{})}
		e.opening[userID] = fl
		e.mu.Unlock()

		db, err := e.openSQLite(userID)

		e.mu.Lock()
		delete(e.opening, userID)
		if err != nil {
			fl.err = err
			close(fl.done)
			e.mu.Unlock()
			return nil, err
		}
		if e.closed {
			fl.err = ErrJournalClosed
			close(fl.done)
			e.mu.Unlock()
			_ = db.Close()
			return nil, ErrJournalClosed
		}
		tl := &tenantLog{db: db, refs: 1}
		tl.touch()
		e.logs[userID] = tl
		close(fl.done)
		e.mu.Unlock()
		return tl, nil
	}
}

func (e *Engine) releaseLog(tl *tenantLog) {
	if tl == nil {
		return
	}
	tl.touch()
	e.mu.Lock()
	tl.refs--
	e.mu.Unlock()
}

// Append durably records an immutable Event in tc's Journal, updates projections in strict
// monotonic seq order, and fans out to live subscribers.
func (e *Engine) Append(tc *tenant.Context, kind EventKind, workspaceID, threadID, turnID, actorID string, payload any) (Event, error) {
	if tc == nil {
		return Event{}, tenant.ErrUnauthenticated
	}
	return e.AppendForUser(tc.UserID, kind, workspaceID, threadID, turnID, actorID, payload)
}

// AppendForUser appends directly by userID (used during V1 migration, startup recovery, or internal hooks).
func (e *Engine) AppendForUser(userID int64, kind EventKind, workspaceID, threadID, turnID, actorID string, payload any) (Event, error) {
	return e.appendEvent(userID, BatchEvent{
		Kind: kind, WorkspaceID: workspaceID, ThreadID: threadID, TurnID: turnID, ActorID: actorID, Payload: payload,
	}, nil)
}

// AppendAtSeq commits a fact derived from a projection only if it still
// describes the state immediately before the new event, including on replay.
func (e *Engine) AppendAtSeq(userID int64, after uint64, item BatchEvent) (Event, error) {
	return e.appendEvent(userID, item, &after)
}

func (e *Engine) appendEvent(userID int64, item BatchEvent, after *uint64) (Event, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return Event{}, err
	}
	defer e.releaseLog(tl)

	raw, err := marshalPayload(item.Payload)
	if err != nil {
		return Event{}, err
	}
	if item.Timestamp.IsZero() {
		item.Timestamp = time.Now()
	}
	ev := Event{
		ID:          uuid.NewString(),
		Kind:        item.Kind,
		WorkspaceID: item.WorkspaceID,
		ThreadID:    item.ThreadID,
		TurnID:      item.TurnID,
		ActorID:     item.ActorID,
		Payload:     raw,
		Timestamp:   item.Timestamp.UTC(),
	}

	// Strict lock order: tl.wmu -> e.mu.RLock (released immediately) -> listeners -> non-blocking fanout.
	tl.wmu.Lock()
	defer tl.wmu.Unlock()
	if after != nil {
		seq, err := latestSeqLocked(tl.db)
		if err != nil {
			return Event{}, err
		}
		if seq != *after {
			return Event{}, ErrSequenceChanged
		}
	}
	res, err := tl.db.Exec(
		insertEventSQL,
		ev.ID, string(ev.Kind), ev.WorkspaceID, ev.ThreadID, ev.TurnID, ev.ActorID, string(ev.Payload), ev.Timestamp,
	)
	if err != nil {
		return Event{}, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return Event{}, err
	}
	ev.Seq = uint64(seq)

	e.publish(userID, []Event{ev})
	return ev, nil
}

// BatchEvent describes a single event for atomic batched persistence via AppendBatchForUser.
type BatchEvent struct {
	Kind        EventKind
	WorkspaceID string
	ThreadID    string
	TurnID      string
	ActorID     string
	Payload     any
	Timestamp   time.Time
}

// AppendBatchForUser commits multiple events in a single SQLite transaction under the tenant write lock,
// assigning strictly monotonic seq values and notifying listeners/subscribers in exact order.
func (e *Engine) AppendBatchForUser(userID int64, items []BatchEvent) ([]Event, error) {
	evs, _, err := e.appendBatch(userID, items, "")
	return evs, err
}

// AppendMessage records a send and its side effects once. A retry returns the
// original send event without appending, notifying subscribers or consuming seq.
// The first event is the receipt. Its unique ID survives dequeue, deletion and
// checkpoint eviction without a second store or a change to the journal schema.
func (e *Engine) AppendMessage(userID int64, clientID string, items []BatchEvent) (*Event, error) {
	if clientID == "" || len(items) == 0 || (items[0].Kind != EventTurnUserMessage && items[0].Kind != EventTurnQueued) {
		return nil, errors.New("invalid message batch")
	}
	receiptID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("im-xiaoming.send/"+clientID)).String()
	_, previous, err := e.appendBatch(userID, items, receiptID)
	return previous, err
}

func (e *Engine) appendBatch(userID int64, items []BatchEvent, receiptID string) ([]Event, *Event, error) {
	if len(items) == 0 {
		return nil, nil, nil
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, nil, err
	}
	defer e.releaseLog(tl)

	now := time.Now().UTC()
	evs := make([]Event, len(items))
	for i, it := range items {
		raw, err := marshalPayload(it.Payload)
		if err != nil {
			return nil, nil, fmt.Errorf("encode batch event %d (%s): %w", i, it.Kind, err)
		}
		ts := it.Timestamp.UTC()
		if ts.IsZero() {
			ts = now
		}
		evs[i] = Event{
			ID:          uuid.NewString(),
			Kind:        it.Kind,
			WorkspaceID: it.WorkspaceID,
			ThreadID:    it.ThreadID,
			TurnID:      it.TurnID,
			ActorID:     it.ActorID,
			Payload:     raw,
			Timestamp:   ts,
		}
	}

	tl.wmu.Lock()
	defer tl.wmu.Unlock()
	if receiptID != "" {
		var prior Event
		var payload string
		err := tl.db.QueryRow(`SELECT seq,kind,thread_id,turn_id,payload_json FROM events WHERE id=?`, receiptID).
			Scan(&prior.Seq, &prior.Kind, &prior.ThreadID, &prior.TurnID, &payload)
		if err == nil {
			prior.ID = receiptID
			prior.Payload = json.RawMessage(payload)
			return nil, &prior, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}
		evs[0].ID = receiptID
	}
	tx, err := tl.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(insertEventSQL)
	if err != nil {
		return nil, nil, err
	}
	defer stmt.Close()
	for i := range evs {
		ev := &evs[i]
		res, err := stmt.Exec(ev.ID, string(ev.Kind), ev.WorkspaceID, ev.ThreadID, ev.TurnID, ev.ActorID, string(ev.Payload), ev.Timestamp)
		if err != nil {
			return nil, nil, err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return nil, nil, err
		}
		ev.Seq = uint64(seq)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	e.publish(userID, evs)
	return evs, nil, nil
}

// publish runs after commit while the tenant write lock still orders listeners and subscribers.
func (e *Engine) publish(userID int64, evs []Event) {
	e.mu.RLock()
	listeners := append([]Listener(nil), e.listeners...)
	var subs []*Subscription
	for _, s := range e.subs[userID] {
		subs = append(subs, s)
	}
	e.mu.RUnlock()

	for _, ev := range evs {
		for _, fn := range listeners {
			fn(userID, ev)
		}
		for _, s := range subs {
			select {
			case <-s.Done:
			default:
				select {
				case s.Ch <- ev:
				default:
					s.markOverflow()
				}
			}
		}
	}
}

// Replay reads events with seq > afterSeq in deterministic ascending order.
func (e *Engine) Replay(userID int64, afterSeq uint64, limit int) ([]Event, error) {
	return e.ReplayRange(userID, afterSeq, 0, limit)
}

// ReplayRange reads events with afterSeq < seq <= upToSeq (if upToSeq > 0) in ascending order.
func (e *Engine) ReplayRange(userID int64, afterSeq, upToSeq uint64, limit int) ([]Event, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer e.releaseLog(tl)

	if limit <= 0 {
		limit = 2000
	}
	var rows *sql.Rows
	if upToSeq > 0 {
		rows, err = tl.db.Query(
			`SELECT seq, id, kind, workspace_id, thread_id, turn_id, actor_id, payload_json, created_at FROM events WHERE seq > ? AND seq <= ? ORDER BY seq ASC LIMIT ?`,
			afterSeq, upToSeq, limit,
		)
	} else {
		rows, err = tl.db.Query(
			`SELECT seq, id, kind, workspace_id, thread_id, turn_id, actor_id, payload_json, created_at FROM events WHERE seq > ? ORDER BY seq ASC LIMIT ?`,
			afterSeq, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Event
	for rows.Next() {
		var ev Event
		var kindStr, payloadStr string
		if err := rows.Scan(&ev.Seq, &ev.ID, &kindStr, &ev.WorkspaceID, &ev.ThreadID, &ev.TurnID, &ev.ActorID, &payloadStr, &ev.Timestamp); err != nil {
			return nil, err
		}
		ev.Kind = EventKind(kindStr)
		ev.Payload = json.RawMessage(payloadStr)
		if err := e.legacy.correct(&ev); err != nil {
			return nil, err
		}
		list = append(list, ev)
	}
	return list, rows.Err()
}

// ReplayRangeEach streams a bounded sequence range to fn without retaining a page of
// event payloads in memory. The journal remains the source of truth while projections
// build their read models. fn must not append to this journal.
func (e *Engine) ReplayRangeEach(userID int64, afterSeq, upToSeq uint64, fn func(Event) error) error {
	if fn == nil {
		return errors.New("replay callback is required")
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return err
	}
	defer e.releaseLog(tl)
	if upToSeq == 0 || upToSeq <= afterSeq {
		return nil
	}
	rows, err := tl.db.Query(
		`SELECT seq, id, kind, workspace_id, thread_id, turn_id, actor_id, payload_json, created_at FROM events WHERE seq > ? AND seq <= ? ORDER BY seq ASC`,
		afterSeq, upToSeq,
	)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ev Event
		var kindStr, payloadStr string
		if err := rows.Scan(&ev.Seq, &ev.ID, &kindStr, &ev.WorkspaceID, &ev.ThreadID, &ev.TurnID, &ev.ActorID, &payloadStr, &ev.Timestamp); err != nil {
			return err
		}
		ev.Kind = EventKind(kindStr)
		ev.Payload = json.RawMessage(payloadStr)
		if err := e.legacy.correct(&ev); err != nil {
			return err
		}
		if err := fn(ev); err != nil {
			return err
		}
	}
	return rows.Err()
}

// TextDeltas visits one kind of text in order within each turn. The partial
// index excludes tool payloads. IDs are tenant-wide and may span threads.
func (e *Engine) TextDeltas(ctx context.Context, userID int64, ids []string, kind EventKind, through uint64, visit func(thread, id string, seq uint64, text string) error) error {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return err
	}
	defer e.releaseLog(tl)
	for batch := range slices.Chunk(ids, 400) {
		params := make([]any, 0, len(batch)+2)
		for _, id := range batch {
			params = append(params, id)
		}
		params = append(params, kind, through)
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		rows, err := tl.db.QueryContext(ctx, `SELECT thread_id,turn_id,seq,payload_json FROM events
            WHERE kind IN ('turn.text_delta','turn.thought_delta') AND turn_id IN (`+placeholders+`)
            AND kind=? AND seq<=? ORDER BY turn_id,seq`, params...)
		if err != nil {
			return err
		}
		if err := readTextDeltas(rows, visit); err != nil {
			return err
		}
	}
	return nil
}

func readTextDeltas(rows *sql.Rows, visit func(thread, id string, seq uint64, text string) error) error {
	defer rows.Close()
	for rows.Next() {
		var thread, id string
		var seq uint64
		var raw []byte
		if err := rows.Scan(&thread, &id, &seq, &raw); err != nil {
			return err
		}
		var delta struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &delta); err != nil {
			return err
		}
		if delta.Text != "" {
			if err := visit(thread, id, seq, delta.Text); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// ToolEvents returns the ordered journal updates for one tool call. Callers merge
// these immutable facts to reconstruct the full detail on demand.
func (e *Engine) ToolEvents(userID int64, threadID, turnID, toolCallID string) ([]json.RawMessage, error) {
	if strings.TrimSpace(toolCallID) == "" || (strings.TrimSpace(threadID) == "" && strings.TrimSpace(turnID) == "") {
		return nil, errors.New("threadId/turnId and toolCallId required")
	}
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, err
	}
	defer e.releaseLog(tl)
	query := `SELECT payload_json FROM events WHERE kind = 'turn.tool' AND thread_id = ? AND turn_id = (
		SELECT turn_id FROM events WHERE kind = 'turn.tool' AND thread_id = ? AND json_extract(payload_json, '$.toolCallId') = ? ORDER BY seq ASC LIMIT 1
	) AND json_extract(payload_json, '$.toolCallId') = ? ORDER BY seq ASC`
	args := []any{threadID, threadID, toolCallID, toolCallID}
	if turnID != "" {
		query = `SELECT payload_json FROM events WHERE kind = 'turn.tool' AND turn_id = ? AND json_extract(payload_json, '$.toolCallId') = ?`
		args = []any{turnID, toolCallID}
		if threadID != "" {
			query = `SELECT payload_json FROM events WHERE kind = 'turn.tool' AND thread_id = ? AND turn_id = ? AND json_extract(payload_json, '$.toolCallId') = ?`
			args = []any{threadID, turnID, toolCallID}
		}
		query += ` ORDER BY seq ASC`
	}
	rows, err := tl.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var payloads []json.RawMessage
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		payloads = append(payloads, json.RawMessage(raw))
	}
	return payloads, rows.Err()
}

func (e *Engine) HasQueueHistory(userID int64) (bool, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return false, err
	}
	defer e.releaseLog(tl)
	var found bool
	err = tl.db.QueryRow("SELECT EXISTS(SELECT 1 FROM events WHERE kind IN (?, ?))", EventTurnQueued, EventTurnQueueRevised).Scan(&found)
	return found, err
}

// LatestSeq returns the highest persisted seq for userID.
func (e *Engine) LatestSeq(userID int64) (uint64, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return 0, err
	}
	defer e.releaseLog(tl)
	return latestSeqLocked(tl.db)
}

func latestSeqLocked(db *sql.DB) (uint64, error) {
	var seq sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(seq) FROM events`).Scan(&seq); err != nil {
		return 0, err
	}
	if !seq.Valid {
		return 0, nil
	}
	return uint64(seq.Int64), nil
}

// Subscribe atomically registers a live subscription under the tenant write lock and returns
// the exact snapshotSeq boundary. Every event with seq > snapshotSeq is guaranteed to arrive
// on sub.Ch in order, while afterSeq < seq <= snapshotSeq can be replayed via ReplayRange.
func (e *Engine) Subscribe(userID int64, bufSize int) (*Subscription, uint64, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, 0, err
	}
	defer e.releaseLog(tl)

	if bufSize <= 0 {
		bufSize = 512
	}
	sub := &Subscription{
		ID:     e.nextSubID.Add(1),
		UserID: userID,
		Ch:     make(chan Event, bufSize),
		Done:   make(chan struct{}),
	}

	tl.wmu.Lock()
	snapshotSeq, err := latestSeqLocked(tl.db)
	if err != nil {
		tl.wmu.Unlock()
		return nil, 0, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		tl.wmu.Unlock()
		return nil, 0, ErrJournalClosed
	}
	if e.subs[userID] == nil {
		e.subs[userID] = make(map[uint64]*Subscription)
	}
	e.subs[userID][sub.ID] = sub
	e.mu.Unlock()
	tl.wmu.Unlock()

	return sub, snapshotSeq, nil
}

func (e *Engine) Unsubscribe(sub *Subscription) {
	if sub == nil {
		return
	}
	sub.Close()
	e.mu.Lock()
	if bucket := e.subs[sub.UserID]; bucket != nil {
		delete(bucket, sub.ID)
		if len(bucket) == 0 {
			delete(e.subs, sub.UserID)
		}
	}
	e.mu.Unlock()
}

const (
	checkpointMagic      = "CBCP"
	checkpointHeaderSize = 16 // 4-byte magic + 4-byte schemaVersion + 8-byte seq
)

func (e *Engine) checkpointPath(userID int64) string {
	return filepath.Join(e.dataDir, "tenants", fmt.Sprintf("u%d", userID), "checkpoint.bin")
}

func (e *Engine) checkpointMutex(userID int64) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cpLocks == nil {
		e.cpLocks = make(map[int64]*sync.Mutex)
	}
	m, ok := e.cpLocks[userID]
	if !ok {
		m = &sync.Mutex{}
		e.cpLocks[userID] = m
	}
	return m
}

func readCheckpointHeader(path string) (ver int, seq uint64, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	var hdr [checkpointHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0, 0, false
	}
	if string(hdr[0:4]) != checkpointMagic {
		return 0, 0, false
	}
	return int(binary.BigEndian.Uint32(hdr[4:8])), binary.BigEndian.Uint64(hdr[8:16]), true
}

func validateCheckpointPayloadSeq(expectedSeq uint64, raw []byte) bool {
	var meta struct {
		LastSeq *uint64 `json:"lastSeq"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return false
	}
	return meta.LastSeq != nil && *meta.LastSeq == expectedSeq
}

func quarantineSidecarFile(finalPath string) error {
	if _, err := os.Stat(finalPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	quarantinePath := fmt.Sprintf("%s.corrupt.%d", finalPath, time.Now().UTC().UnixNano())
	if err := os.Rename(finalPath, quarantinePath); err != nil {
		if removeErr := os.Remove(finalPath); removeErr != nil && !os.IsNotExist(removeErr) {
			return err
		}
	}
	return nil
}

func readAndValidateSidecar(path string, expectedVer int) (seq uint64, raw []byte, found bool, versionMismatch bool, corrupt bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil, false, false, false
	}
	defer f.Close()
	var hdr [checkpointHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || string(hdr[0:4]) != checkpointMagic {
		return 0, nil, false, false, true
	}
	ver := int(binary.BigEndian.Uint32(hdr[4:8]))
	seq = binary.BigEndian.Uint64(hdr[8:16])
	if ver != expectedVer {
		return 0, nil, false, true, false
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, nil, false, false, true
	}
	raw, readErr := io.ReadAll(gz)
	closeErr := gz.Close()
	if readErr != nil || closeErr != nil {
		return 0, nil, false, false, true
	}
	if !validateCheckpointPayloadSeq(seq, raw) {
		return 0, nil, false, false, true
	}
	return seq, raw, true, false, false
}

// QuarantineCheckpoint moves any invalid checkpoint sidecar aside and clears legacy SQLite
// checkpoint state so it can neither be reloaded nor block future valid checkpoints.
func (e *Engine) QuarantineCheckpoint(userID int64) error {
	if userID <= 0 {
		return tenant.ErrUnauthenticated
	}
	cpMu := e.checkpointMutex(userID)
	cpMu.Lock()
	sidecarErr := quarantineSidecarFile(e.checkpointPath(userID))
	cpMu.Unlock()

	tl, err := e.acquireLog(userID)
	if err != nil {
		if sidecarErr != nil {
			return sidecarErr
		}
		return err
	}
	defer e.releaseLog(tl)

	tl.wmu.Lock()
	_, dbErr := tl.db.Exec(`DELETE FROM projection_checkpoints WHERE id = 1`)
	tl.wmu.Unlock()
	if sidecarErr != nil {
		return sidecarErr
	}
	return dbErr
}

// SaveCheckpoint persists a materialized projection snapshot to an atomic, gzip-compressed
// per-tenant sidecar file strictly outside journal.db and tl.wmu so Append/SendMessage never
// stall on multi-megabyte checkpoint serialization or SQLite WAL writes.
func (e *Engine) SaveCheckpoint(userID int64, schemaVersion int, seq uint64, stateJSON []byte) error {
	schemaVersion = e.legacy.version(schemaVersion)
	if userID <= 0 {
		return tenant.ErrUnauthenticated
	}
	if !validateCheckpointPayloadSeq(seq, stateJSON) {
		return fmt.Errorf("checkpoint payload lastSeq does not match header seq %d", seq)
	}
	cpMu := e.checkpointMutex(userID)
	cpMu.Lock()
	defer cpMu.Unlock()

	finalPath := e.checkpointPath(userID)
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return err
	}

	if existingVer, existingSeq, ok := readCheckpointHeader(finalPath); ok {
		if existingVer == schemaVersion && seq < existingSeq {
			if validSeq, _, found, _, corrupt := readAndValidateSidecar(finalPath, schemaVersion); found && !corrupt && validSeq == existingSeq {
				return nil
			}
			_ = quarantineSidecarFile(finalPath)
		}
	}

	tmpPath := fmt.Sprintf("%s.tmp.%s", finalPath, uuid.NewString())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}

	var hdr [checkpointHeaderSize]byte
	copy(hdr[0:4], checkpointMagic)
	binary.BigEndian.PutUint32(hdr[4:8], uint32(schemaVersion))
	binary.BigEndian.PutUint64(hdr[8:16], seq)
	if _, err := f.Write(hdr[:]); err != nil {
		cleanup()
		return err
	}

	gz, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		cleanup()
		return err
	}
	if _, err := gz.Write(stateJSON); err != nil {
		_ = gz.Close()
		cleanup()
		return err
	}
	if err := gz.Close(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// LoadCheckpoint loads the latest projection snapshot matching schemaVersion, preferring the
// lock-free atomic sidecar file and falling back seamlessly to legacy SQLite checkpoints.
func (e *Engine) LoadCheckpoint(userID int64, schemaVersion int) (uint64, []byte, bool, error) {
	schemaVersion = e.legacy.version(schemaVersion)
	if userID <= 0 {
		return 0, nil, false, tenant.ErrUnauthenticated
	}
	cpMu := e.checkpointMutex(userID)
	cpMu.Lock()
	finalPath := e.checkpointPath(userID)
	seq, raw, found, verMismatch, corrupt := readAndValidateSidecar(finalPath, schemaVersion)
	if corrupt {
		_ = quarantineSidecarFile(finalPath)
	}
	cpMu.Unlock()
	if verMismatch {
		return 0, nil, false, nil
	}
	if found {
		return seq, raw, true, nil
	}

	tl, err := e.acquireLog(userID)
	if err != nil {
		return 0, nil, false, err
	}
	defer e.releaseLog(tl)

	var ver int
	var stateStr string
	err = tl.db.QueryRow(`SELECT schema_version, seq, state_json FROM projection_checkpoints WHERE id = 1`).Scan(&ver, &seq, &stateStr)
	if err == sql.ErrNoRows {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	if ver != schemaVersion {
		return 0, nil, false, nil
	}
	if !validateCheckpointPayloadSeq(seq, []byte(stateStr)) {
		tl.wmu.Lock()
		_, _ = tl.db.Exec(`DELETE FROM projection_checkpoints WHERE id = 1`)
		tl.wmu.Unlock()
		return 0, nil, false, nil
	}
	return seq, []byte(stateStr), true, nil
}

// EvictIdle safely closes tenant DB handles that have zero active operations, zero active
// subscribers, and have been idle longer than maxIdle.
func (e *Engine) EvictIdle(maxIdle time.Duration) int {
	cutoff := time.Now().Add(-maxIdle).UnixNano()
	e.mu.Lock()
	var toClose []*tenantLog
	for uid, tl := range e.logs {
		if tl.refs > 0 || len(e.subs[uid]) > 0 {
			continue
		}
		if tl.lastUsed.Load() < cutoff {
			tl.closed = true
			toClose = append(toClose, tl)
			delete(e.logs, uid)
		}
	}
	e.mu.Unlock()

	for _, tl := range toClose {
		_ = tl.db.Close()
	}
	return len(toClose)
}

func (e *Engine) Close() error {
	e.mu.Lock()
	e.closed = true
	var toClose []*tenantLog
	for id, tl := range e.logs {
		tl.closed = true
		toClose = append(toClose, tl)
		delete(e.logs, id)
	}
	for uid, bucket := range e.subs {
		for _, s := range bucket {
			s.Close()
		}
		delete(e.subs, uid)
	}
	e.mu.Unlock()

	var firstErr error
	for _, tl := range toClose {
		tl.wmu.Lock()
		if err := tl.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		tl.wmu.Unlock()
	}
	return firstErr
}

func marshalPayload(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage(`{}`), nil
	}
	// Marshal RawMessage too: validate JSON and detach from the caller's buffer
	// before persisting and publishing to asynchronous subscribers.
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}
