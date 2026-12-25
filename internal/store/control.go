package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"

	"im-xiaoming/internal/pkg/sqliteutil"
)

var ErrNotFound = errors.New("not found")

const controlSchemaSQL = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	display_name TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'user',
	disabled INTEGER NOT NULL DEFAULT 0,
	workspace_root TEXT NOT NULL DEFAULT '',
	skills_root TEXT NOT NULL DEFAULT '',
	allowed_agents_json TEXT NOT NULL DEFAULT '["*"]',
	allowed_models_json TEXT NOT NULL DEFAULT '["*"]',
	quota_limit_2h REAL NOT NULL DEFAULT 0,
	quota_limit_day REAL NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS auth_tokens (
	token TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	expires_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS agents (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	backend TEXT NOT NULL,
	command TEXT NOT NULL,
	args_json TEXT NOT NULL DEFAULT '[]',
	env_json TEXT NOT NULL DEFAULT '{}',
	icon TEXT NOT NULL DEFAULT 'sparkles',
	specialty TEXT NOT NULL DEFAULT '',
	default_model TEXT NOT NULL DEFAULT '',
	default_effort TEXT NOT NULL DEFAULT 'medium',
	models_json TEXT NOT NULL DEFAULT '[]',
	system_prompt TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	builtin INTEGER NOT NULL DEFAULT 0,
	admin_only INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	relay_id TEXT REFERENCES relay_profiles(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS model_pricing (
	model_pattern TEXT PRIMARY KEY,
	input_per_m_usd REAL NOT NULL DEFAULT 0,
	output_per_m_usd REAL NOT NULL DEFAULT 0,
	cache_per_m_usd REAL NOT NULL DEFAULT 0,
	per_turn_usd REAL NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS system_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS relay_profiles (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	base_url TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT 'codex',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_agent_defaults (
	user_id INTEGER NOT NULL,
	agent_id TEXT NOT NULL,
	default_model TEXT,
	default_effort TEXT,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_id, agent_id)
);

-- Workspace, skills and runtime directories survive account removal and are keyed by username.
CREATE TABLE IF NOT EXISTS retired_usernames (
	username TEXT PRIMARY KEY COLLATE NOCASE
);
CREATE TRIGGER IF NOT EXISTS retire_username AFTER DELETE ON users
BEGIN
	INSERT OR IGNORE INTO retired_usernames(username) VALUES (OLD.username);
	DELETE FROM user_agent_defaults WHERE user_id = OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS prevent_username_reuse BEFORE INSERT ON users
WHEN EXISTS (SELECT 1 FROM retired_usernames WHERE username = NEW.username)
BEGIN
	SELECT RAISE(ABORT, '该用户名已保留，请使用其他用户名');
END;

CREATE TABLE IF NOT EXISTS mcp_servers (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	transport TEXT NOT NULL DEFAULT 'stdio',
	command TEXT NOT NULL DEFAULT '',
	args_json TEXT NOT NULL DEFAULT '[]',
	url TEXT NOT NULL DEFAULT '',
	headers_json TEXT NOT NULL DEFAULT '{}',
	env_json TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	apply_to_all INTEGER NOT NULL DEFAULT 1,
	agent_ids_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS scheduled_jobs (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	schedule_kind TEXT NOT NULL DEFAULT 'cron',
	cron_expr TEXT NOT NULL DEFAULT '',
	interval_sec INTEGER NOT NULL DEFAULT 0,
	run_at DATETIME,
	timezone TEXT NOT NULL DEFAULT 'UTC',
	executor_kind TEXT NOT NULL DEFAULT 'agent_turn',
	workspace_id TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL DEFAULT '{}',
	misfire_policy TEXT NOT NULL DEFAULT 'skip',
	concurrency_policy TEXT NOT NULL DEFAULT 'forbid',
	timeout_sec INTEGER NOT NULL DEFAULT 600,
	next_run_at DATETIME,
	last_run_at DATETIME,
	last_run_id TEXT NOT NULL DEFAULT '',
	last_status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS agenda_ownership (
 job_id TEXT PRIMARY KEY REFERENCES scheduled_jobs(id) ON DELETE CASCADE,
 phase TEXT NOT NULL CHECK (phase IN ('frozen','agenda','returning','legacy'))
);
CREATE TABLE IF NOT EXISTS agenda_cursor (
 user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 seq INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS agenda_due (
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 item_id TEXT NOT NULL,
 action_id TEXT NOT NULL,
 revision INTEGER NOT NULL,
 trigger_key TEXT NOT NULL,
 due_ms INTEGER NOT NULL,
 legacy_id TEXT NOT NULL,
 PRIMARY KEY(user_id,item_id,action_id)
);
CREATE INDEX IF NOT EXISTS idx_agenda_due ON agenda_due(due_ms);
CREATE INDEX IF NOT EXISTS idx_scheduled_jobs_user ON scheduled_jobs(user_id);
CREATE INDEX IF NOT EXISTS idx_scheduled_jobs_due ON scheduled_jobs(enabled, next_run_at);

CREATE TABLE IF NOT EXISTS scheduled_runs (
	id TEXT PRIMARY KEY,
	job_id TEXT NOT NULL,
	user_id INTEGER NOT NULL,
	trigger_kind TEXT NOT NULL DEFAULT 'scheduled',
	status TEXT NOT NULL DEFAULT 'running',
	thread_id TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at DATETIME,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	exit_code INTEGER,
	output_summary TEXT NOT NULL DEFAULT '',
	error_text TEXT NOT NULL DEFAULT '',
	FOREIGN KEY(job_id) REFERENCES scheduled_jobs(id) ON DELETE CASCADE,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_scheduled_runs_job ON scheduled_runs(job_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_scheduled_runs_user ON scheduled_runs(user_id, started_at DESC);

CREATE TABLE IF NOT EXISTS thread_shares (
	owner_user_id  INTEGER NOT NULL,
	thread_id      TEXT    NOT NULL,
	target_user_id INTEGER NOT NULL,
	permission     TEXT    NOT NULL DEFAULT 'view' CHECK (permission IN ('view', 'collaborate')),
	created_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (owner_user_id, thread_id, target_user_id),
	CHECK (owner_user_id != target_user_id),
	FOREIGN KEY (owner_user_id)  REFERENCES users(id) ON DELETE CASCADE,
	FOREIGN KEY (target_user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_thread_shares_target ON thread_shares(target_user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_thread_shares_owner_thread ON thread_shares(owner_user_id, thread_id);

CREATE TABLE IF NOT EXISTS workspace_shares (
	owner_user_id            INTEGER NOT NULL,
	workspace_id             TEXT    NOT NULL,
	target_user_id           INTEGER NOT NULL,
	permission               TEXT    NOT NULL DEFAULT 'view' CHECK (permission IN ('view', 'collaborate')),
	include_existing_threads INTEGER NOT NULL DEFAULT 0,
	shared_since_seq         INTEGER NOT NULL DEFAULT 0,
	created_at               DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at               DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (owner_user_id, workspace_id, target_user_id),
	CHECK (owner_user_id != target_user_id),
	FOREIGN KEY (owner_user_id)  REFERENCES users(id) ON DELETE CASCADE,
	FOREIGN KEY (target_user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_workspace_shares_target ON workspace_shares(target_user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_workspace_shares_owner_ws ON workspace_shares(owner_user_id, workspace_id);

CREATE TABLE IF NOT EXISTS share_summaries (
	owner_user_id   INTEGER NOT NULL,
	target_type     TEXT    NOT NULL CHECK (target_type IN ('thread', 'workspace')),
	target_id       TEXT    NOT NULL,
	status          TEXT    NOT NULL DEFAULT 'generating' CHECK (status IN ('idle', 'generating', 'ready', 'error')),
	summary         TEXT    NOT NULL DEFAULT '',
	highlights_json TEXT    NOT NULL DEFAULT '[]',
	source_seq      INTEGER NOT NULL DEFAULT 0,
	edited_by_user  INTEGER NOT NULL DEFAULT 0,
	generated_at    DATETIME,
	updated_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (owner_user_id, target_type, target_id),
	FOREIGN KEY (owner_user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS user_contacts (
	user_low_id  INTEGER NOT NULL,
	user_high_id INTEGER NOT NULL,
	requester_id INTEGER NOT NULL,
	status       TEXT    NOT NULL CHECK (status IN ('pending', 'accepted', 'rejected')),
	note         TEXT    NOT NULL DEFAULT '',
	created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_low_id, user_high_id),
	CHECK (user_low_id < user_high_id),
	CHECK (requester_id = user_low_id OR requester_id = user_high_id),
	FOREIGN KEY (user_low_id)  REFERENCES users(id) ON DELETE CASCADE,
	FOREIGN KEY (user_high_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_user_contacts_low  ON user_contacts(user_low_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_contacts_high ON user_contacts(user_high_id, status, updated_at DESC);
`

// ControlStore holds the global control plane (users, auth tokens, agents, pricing).
// Tenant data NEVER lives here; it lives exclusively in per-tenant Event Journals.
type ControlStore struct {
	db  *sql.DB
	wmu sync.Mutex
}

func NewControlStore(dataDir string) (*ControlStore, error) {
	p := filepath.Join(dataDir, "control.db")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	dsn, absPath, err := sqliteutil.FileDSN(p, "journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(8000)", "foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := sqliteutil.VerifyDatabasePath(db, absPath); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify control db path: %w", err)
	}
	if _, err := db.Exec(controlSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init control schema: %w", err)
	}
	// Non-destructive column upgrades for existing control.db instances.
	for _, alter := range []struct {
		desc string
		sql  string
	}{
		{"agent admin_only", `ALTER TABLE agents ADD COLUMN admin_only INTEGER NOT NULL DEFAULT 0`},
		{"agent sort_order", `ALTER TABLE agents ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0`},
		{"agent relay binding", `ALTER TABLE agents ADD COLUMN relay_id TEXT REFERENCES relay_profiles(id)`},
	} {
		if err := sqliteutil.EnsureColumn(db, alter.sql); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("upgrade %s: %w", alter.desc, err)
		}
	}
	return &ControlStore{db: db}, nil
}

func (s *ControlStore) Close() error { return s.db.Close() }

type rowScanner interface{ Scan(dest ...any) error }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func defaultSlice(s []string, def string) []string {
	if len(s) == 0 {
		return []string{def}
	}
	return s
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
