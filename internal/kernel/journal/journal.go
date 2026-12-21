package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/sqliteutil"
)

var (
	ErrJournalClosed   = errors.New("journal engine closed")
	ErrSequenceChanged = errors.New("journal advanced since read")
)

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

func (e *Engine) openSQLite(userID int64) (*sql.DB, error) {
	p := filepath.Join(e.dataDir, "tenants", fmt.Sprintf("u%d", userID), "journal.db")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	dsn, absPath, err := sqliteutil.FileDSN(p, "journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(8000)")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	if err := sqliteutil.VerifyDatabasePath(db, absPath); err != nil {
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
