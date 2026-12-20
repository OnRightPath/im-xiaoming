package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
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
	privacy_enabled INTEGER NOT NULL DEFAULT 1,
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
`

const (
	SettingPrivacyEnabled        = "privacy_enabled"
	SettingPrivacyFailClosed     = "privacy_fail_closed"
	SettingPrivacyFUSENER        = "privacy_fuse_ner"
	SettingACPIdleSec            = "acp_idle_sec"
	SettingThreadAutoArchiveDays = "thread_auto_archive_days"
	SettingNonAdminAuthPolicy    = "non_admin_auth_policy"
	SettingMCPSeeded             = "mcp_seeded"
)

type UserRecord struct {
	ID             int64     `json:"id"`
	Username       string    `json:"username"`
	PasswordHash   string    `json:"-"`
	DisplayName    string    `json:"displayName"`
	Role           string    `json:"role"`
	Disabled       bool      `json:"disabled"`
	WorkspaceRoot  string    `json:"workspaceRoot"`
	SkillsRoot     string    `json:"skillsRoot"`
	AllowedAgents  []string  `json:"allowedAgents"`
	AllowedModels  []string  `json:"allowedModels"`
	QuotaLimit2h   float64   `json:"quotaLimit2h"`
	QuotaLimitDay  float64   `json:"quotaLimitDay"`
	PrivacyEnabled bool      `json:"privacyEnabled"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// IsIsolated is deliberately fail-closed across profile/configuration changes.
func (a *AgentRecord) IsIsolated() bool {
	return a != nil && (a.Backend == "isolated" || strings.HasPrefix(a.ID, "isolated-") || strings.HasPrefix(a.Command, "isolated:"))
}

// SandboxID resolves the operator-managed execution profile, which may be shared
// by multiple isolated agents. Credentials and conversations stay agent-specific.
func (a *AgentRecord) SandboxID() string {
	if a == nil || a.Backend != "isolated" || !strings.HasPrefix(a.Command, "isolated:") {
		return ""
	}
	return strings.TrimPrefix(a.Command, "isolated:")
}

type AgentRecord struct {
	RelayID       string            `json:"relayId,omitempty"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Backend       string            `json:"backend"`
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	Icon          string            `json:"icon"`
	Specialty     string            `json:"specialty"`
	DefaultModel  string            `json:"defaultModel"`
	DefaultEffort string            `json:"defaultEffort"`
	Models        []string          `json:"models"`
	SystemPrompt  string            `json:"systemPrompt"`
	Enabled       bool              `json:"enabled"`
	Builtin       bool              `json:"builtin"`
	AdminOnly     bool              `json:"adminOnly"`
	SortOrder     int               `json:"sortOrder"`
}

// UserAgentDefault stores a tenant's pinned default model and/or thinking effort for an agent.
// A nil pointer means inherit the agent record's default; a pointer to "" means explicitly cleared.
type UserAgentDefault struct {
	UserID        int64
	AgentID       string
	DefaultModel  *string
	DefaultEffort *string
}

// ResolveAgentDefaults computes the effective default model and thinking effort for a user+agent pair.
func ResolveAgentDefaults(ag *AgentRecord, pref *UserAgentDefault) (model, effort string) {
	if ag != nil {
		model = strings.TrimSpace(ag.DefaultModel)
		effort = strings.TrimSpace(ag.DefaultEffort)
	}
	if pref != nil {
		if pref.DefaultModel != nil {
			model = strings.TrimSpace(*pref.DefaultModel)
		}
		if pref.DefaultEffort != nil {
			effort = strings.TrimSpace(*pref.DefaultEffort)
		}
	}
	return model, effort
}

// PublicAgentView is the sanitized DTO returned to non-admin bootstrap queries.
// Host commands, args, env secrets, and system prompts are strictly omitted.
type PublicAgentView struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Backend       string   `json:"backend"`
	Icon          string   `json:"icon"`
	Specialty     string   `json:"specialty"`
	DefaultModel  string   `json:"defaultModel"`
	DefaultEffort string   `json:"defaultEffort"`
	Models        []string `json:"models"`
	Enabled       bool     `json:"enabled"`
	Builtin       bool     `json:"builtin"`
	AdminOnly     bool     `json:"adminOnly"`
	SortOrder     int      `json:"sortOrder"`
	AuthState     string   `json:"authState,omitempty"`
	AuthDetail    string   `json:"authDetail,omitempty"`
	CanManageAuth bool     `json:"canManageAuth,omitempty"`
}

func (a *AgentRecord) ToPublic() PublicAgentView {
	return PublicAgentView{
		ID:            a.ID,
		Name:          a.Name,
		Backend:       a.Backend,
		Icon:          a.Icon,
		Specialty:     a.Specialty,
		DefaultModel:  a.DefaultModel,
		DefaultEffort: a.DefaultEffort,
		Models:        nonNil(a.Models),
		Enabled:       a.Enabled,
		Builtin:       a.Builtin,
		AdminOnly:     a.AdminOnly,
		SortOrder:     a.SortOrder,
	}
}

// AdminAgentView exposes command/config metadata to admins while keeping Env values write-only.
type AdminAgentView struct {
	RelayID         string   `json:"relayId,omitempty"`
	SandboxID       string   `json:"sandboxId,omitempty"`
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Backend         string   `json:"backend"`
	Command         string   `json:"command"`
	Args            []string `json:"args"`
	EnvKeys         []string `json:"envKeys"`
	Icon            string   `json:"icon"`
	Specialty       string   `json:"specialty"`
	DefaultModel    string   `json:"defaultModel"`
	DefaultEffort   string   `json:"defaultEffort"`
	Models          []string `json:"models"`
	SystemPrompt    string   `json:"systemPrompt"`
	Enabled         bool     `json:"enabled"`
	Builtin         bool     `json:"builtin"`
	AdminOnly       bool     `json:"adminOnly"`
	SortOrder       int      `json:"sortOrder"`
	AuthState       string   `json:"authState,omitempty"`
	AuthDetail      string   `json:"authDetail,omitempty"`
	CanManageAuth   bool     `json:"canManageAuth,omitempty"`
	CommandFound    bool     `json:"commandFound"`
	ActiveConns     int      `json:"activeConns"`
	InFlightConns   int      `json:"inFlightConns"`
	LastError       string   `json:"lastError,omitempty"`
	HasIsolatedHome bool     `json:"hasIsolatedHome,omitempty"`
}

// MCPServerRecord stores a configurable MCP server injected into ACP sessions.
// Headers and Env values are stored server-side and never echoed back to clients.
type MCPServerRecord struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Transport  string            `json:"transport"` // stdio | http | sse
	Command    string            `json:"command"`
	Args       []string          `json:"args"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"-"`
	Env        map[string]string `json:"-"`
	Enabled    bool              `json:"enabled"`
	ApplyToAll bool              `json:"applyToAll"`
	AgentIDs   []string          `json:"agentIds"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

// AdminMCPServerView is the sanitized DTO returned to admins; Header/Env values remain write-only.
type AdminMCPServerView struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Transport  string   `json:"transport"`
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	URL        string   `json:"url"`
	HeaderKeys []string `json:"headerKeys"`
	EnvKeys    []string `json:"envKeys"`
	Enabled    bool     `json:"enabled"`
	ApplyToAll bool     `json:"applyToAll"`
	AgentIDs   []string `json:"agentIds"`
}

func (m *MCPServerRecord) ToAdmin() AdminMCPServerView {
	hKeys := make([]string, 0, len(m.Headers))
	for k := range m.Headers {
		hKeys = append(hKeys, k)
	}
	sort.Strings(hKeys)
	eKeys := make([]string, 0, len(m.Env))
	for k := range m.Env {
		eKeys = append(eKeys, k)
	}
	sort.Strings(eKeys)
	return AdminMCPServerView{
		ID:         m.ID,
		Name:       m.Name,
		Transport:  m.Transport,
		Command:    m.Command,
		Args:       nonNil(m.Args),
		URL:        m.URL,
		HeaderKeys: hKeys,
		EnvKeys:    eKeys,
		Enabled:    m.Enabled,
		ApplyToAll: m.ApplyToAll,
		AgentIDs:   nonNil(m.AgentIDs),
	}
}

func (a *AgentRecord) ToAdmin() AdminAgentView {
	keys := make([]string, 0, len(a.Env))
	for k := range a.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return AdminAgentView{
		RelayID:       a.RelayID,
		SandboxID:     a.SandboxID(),
		ID:            a.ID,
		Name:          a.Name,
		Backend:       a.Backend,
		Command:       a.Command,
		Args:          nonNil(a.Args),
		EnvKeys:       keys,
		Icon:          a.Icon,
		Specialty:     a.Specialty,
		DefaultModel:  a.DefaultModel,
		DefaultEffort: a.DefaultEffort,
		Models:        nonNil(a.Models),
		SystemPrompt:  a.SystemPrompt,
		Enabled:       a.Enabled,
		Builtin:       a.Builtin,
		AdminOnly:     a.AdminOnly,
		SortOrder:     a.SortOrder,
	}
}

type PricingRecord struct {
	ModelPattern string  `json:"modelPattern"`
	InputPerM    float64 `json:"inputPerMUsd"`
	OutputPerM   float64 `json:"outputPerMUsd"`
	CachePerM    float64 `json:"cachePerMUsd"`
	PerTurn      float64 `json:"perTurnUsd"`
}

// RelayProfile stores a saved upstream relay endpoint and its secret key (server-side only).
type RelayProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	BaseURL   string    `json:"baseUrl"`
	APIKey    string    `json:"-"`
	Provider  string    `json:"provider"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// RelayView is the sanitized DTO returned to admins; raw API keys are never sent back.
type RelayView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseUrl"`
	KeyMask  string `json:"keyMask"`
	HasKey   bool   `json:"hasKey"`
	Provider string `json:"provider"`
}

func (p *RelayProfile) ToView() RelayView {
	return RelayView{
		ID:       p.ID,
		Name:     p.Name,
		BaseURL:  p.BaseURL,
		KeyMask:  MaskSecret(p.APIKey),
		HasKey:   strings.TrimSpace(p.APIKey) != "",
		Provider: p.Provider,
	}
}

func MaskSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

// ControlStore holds the global control plane (users, auth tokens, agents, pricing).
// Tenant data NEVER lives here; it lives exclusively in per-tenant Event Journals.
type ControlStore struct {
	db  *sql.DB
	wmu sync.Mutex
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

func NewControlStore(dataDir string) (*ControlStore, error) {
	p := filepath.Join(dataDir, "control.db")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	dsn, absPath, err := sqliteFileDSN(p, "journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(8000)", "foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := verifySQLiteDatabasePath(db, absPath); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify control db path: %w", err)
	}
	if _, err := db.Exec(controlSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init control schema: %w", err)
	}
	// Non-destructive column upgrade for existing control.db instances.
	_, _ = db.Exec(`ALTER TABLE agents ADD COLUMN admin_only INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`ALTER TABLE agents ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0`)
	if _, err := db.Exec(`ALTER TABLE agents ADD COLUMN relay_id TEXT REFERENCES relay_profiles(id)`); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
		db.Close()
		return nil, fmt.Errorf("upgrade agent relay binding: %w", err)
	}
	_, _ = db.Exec(`ALTER TABLE users ADD COLUMN privacy_enabled INTEGER NOT NULL DEFAULT 1`)
	return &ControlStore{db: db}, nil
}

func (s *ControlStore) Close() error { return s.db.Close() }

func (s *ControlStore) CountUsers() (int, error) {
	var n int
	return n, s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
}

func (s *ControlStore) CreateUser(u *UserRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ag, _ := json.Marshal(defaultSlice(u.AllowedAgents, "*"))
	md, _ := json.Marshal(defaultSlice(u.AllowedModels, "*"))
	res, err := s.db.Exec(`
		INSERT INTO users (username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day, privacy_enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.Username, u.PasswordHash, u.DisplayName, u.Role, b2i(u.Disabled),
		u.WorkspaceRoot, u.SkillsRoot, string(ag), string(md), u.QuotaLimit2h, u.QuotaLimitDay, b2i(u.PrivacyEnabled),
	)
	if err != nil {
		return err
	}
	u.ID, _ = res.LastInsertId()
	return nil
}

// UserPatch describes partial updates to a user record applied atomically in a single transaction.
// Unset (nil) fields are left untouched in SQLite so concurrent updates to independent fields
// (such as privacy_enabled vs display_name) never overwrite each other.
type UserPatch struct {
	DisplayName    *string
	PasswordHash   *string
	Role           *string
	Disabled       *bool
	WorkspaceRoot  *string
	SkillsRoot     *string
	AllowedAgents  *[]string
	AllowedModels  *[]string
	QuotaLimit2h   *float64
	QuotaLimitDay  *float64
	PrivacyEnabled *bool
	RevokeTokens   bool
}

func (s *ControlStore) PatchUser(id int64, patch UserPatch) (*UserRecord, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	const selectUserSQL = `SELECT id, username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day, privacy_enabled, created_at, updated_at FROM users WHERE id = ?`
	if _, err := scanUser(tx.QueryRow(selectUserSQL, id)); err != nil {
		return nil, err
	}

	var sets []string
	var args []any
	if patch.DisplayName != nil {
		sets = append(sets, "display_name=?")
		args = append(args, *patch.DisplayName)
	}
	if patch.PasswordHash != nil {
		sets = append(sets, "password_hash=?")
		args = append(args, *patch.PasswordHash)
	}
	if patch.Role != nil {
		sets = append(sets, "role=?")
		args = append(args, *patch.Role)
	}
	if patch.Disabled != nil {
		sets = append(sets, "disabled=?")
		args = append(args, b2i(*patch.Disabled))
	}
	if patch.WorkspaceRoot != nil {
		sets = append(sets, "workspace_root=?")
		args = append(args, *patch.WorkspaceRoot)
	}
	if patch.SkillsRoot != nil {
		sets = append(sets, "skills_root=?")
		args = append(args, *patch.SkillsRoot)
	}
	if patch.AllowedAgents != nil {
		ag, err := json.Marshal(defaultSlice(*patch.AllowedAgents, "*"))
		if err != nil {
			return nil, err
		}
		sets = append(sets, "allowed_agents_json=?")
		args = append(args, string(ag))
	}
	if patch.AllowedModels != nil {
		md, err := json.Marshal(defaultSlice(*patch.AllowedModels, "*"))
		if err != nil {
			return nil, err
		}
		sets = append(sets, "allowed_models_json=?")
		args = append(args, string(md))
	}
	if patch.QuotaLimit2h != nil {
		sets = append(sets, "quota_limit_2h=?")
		args = append(args, *patch.QuotaLimit2h)
	}
	if patch.QuotaLimitDay != nil {
		sets = append(sets, "quota_limit_day=?")
		args = append(args, *patch.QuotaLimitDay)
	}
	if patch.PrivacyEnabled != nil {
		sets = append(sets, "privacy_enabled=?")
		args = append(args, b2i(*patch.PrivacyEnabled))
	}

	if len(sets) > 0 {
		sets = append(sets, "updated_at=CURRENT_TIMESTAMP")
		args = append(args, id)
		if _, err := tx.Exec(`UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
			return nil, err
		}
	}

	if patch.RevokeTokens {
		if _, err := tx.Exec(`DELETE FROM auth_tokens WHERE user_id = ?`, id); err != nil {
			return nil, err
		}
	}

	updated, err := scanUser(tx.QueryRow(selectUserSQL, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *ControlStore) UpdateUser(u *UserRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ag, _ := json.Marshal(defaultSlice(u.AllowedAgents, "*"))
	md, _ := json.Marshal(defaultSlice(u.AllowedModels, "*"))
	_, err := s.db.Exec(`
		UPDATE users SET display_name=?, role=?, disabled=?, workspace_root=?, skills_root=?,
		allowed_agents_json=?, allowed_models_json=?, quota_limit_2h=?, quota_limit_day=?, privacy_enabled=?, updated_at=CURRENT_TIMESTAMP
		WHERE id=?`,
		u.DisplayName, u.Role, b2i(u.Disabled), u.WorkspaceRoot, u.SkillsRoot,
		string(ag), string(md), u.QuotaLimit2h, u.QuotaLimitDay, b2i(u.PrivacyEnabled), u.ID,
	)
	return err
}

// DeleteMember checks the role at write time. Foreign keys revoke all login tokens.
func (s *ControlStore) DeleteMember(id int64) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	res, err := s.db.Exec(`DELETE FROM users WHERE id = ? AND role = 'user'`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *ControlStore) SetUserPrivacyEnabled(id int64, enabled bool) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`UPDATE users SET privacy_enabled=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`, b2i(enabled), id)
	return err
}

func (s *ControlStore) UpdateUserPassword(id int64, passwordHash string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`UPDATE users SET password_hash=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`, passwordHash, id)
	return err
}

func (s *ControlStore) GetUserByUsername(username string) (*UserRecord, error) {
	return scanUser(s.db.QueryRow(`SELECT id, username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day, privacy_enabled, created_at, updated_at FROM users WHERE username = ?`, username))
}

func (s *ControlStore) GetUserByID(id int64) (*UserRecord, error) {
	return scanUser(s.db.QueryRow(`SELECT id, username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day, privacy_enabled, created_at, updated_at FROM users WHERE id = ?`, id))
}

func (s *ControlStore) ListUsers() ([]*UserRecord, error) {
	rows, err := s.db.Query(`SELECT id, username, password_hash, display_name, role, disabled, workspace_root, skills_root, allowed_agents_json, allowed_models_json, quota_limit_2h, quota_limit_day, privacy_enabled, created_at, updated_at FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*UserRecord
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *ControlStore) SaveToken(token string, userID int64, expiresAt time.Time) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`INSERT INTO auth_tokens (token, user_id, expires_at) VALUES (?, ?, ?)`, hashToken(token), userID, expiresAt.UTC())
	return err
}

func (s *ControlStore) ResolveToken(token string) (*UserRecord, error) {
	hashed := hashToken(token)
	var userID int64
	var exp time.Time
	err := s.db.QueryRow(`SELECT user_id, expires_at FROM auth_tokens WHERE token = ?`, hashed).Scan(&userID, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if time.Now().UTC().After(exp) {
		_ = s.DeleteToken(token)
		return nil, ErrNotFound
	}
	return s.GetUserByID(userID)
}

func (s *ControlStore) DeleteToken(token string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_tokens WHERE token = ?`, hashToken(token))
	return err
}

func (s *ControlStore) DeleteTokensByUserID(userID int64) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_tokens WHERE user_id = ?`, userID)
	return err
}

func (s *ControlStore) PurgeExpiredTokens() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_tokens WHERE expires_at <= ?`, time.Now().UTC())
	return err
}

func (s *ControlStore) UpsertAgent(a *AgentRecord) error { return s.writeAgent(a, false) }

// CreateAgent rejects a collision even if another admin saved the same ID after discovery.
func (s *ControlStore) CreateAgent(a *AgentRecord) error { return s.writeAgent(a, true) }

func (s *ControlStore) writeAgent(a *AgentRecord, createOnly bool) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	argsJSON, _ := json.Marshal(nonNil(a.Args))
	envJSON, _ := json.Marshal(nonNilMap(a.Env))
	modelsJSON, _ := json.Marshal(nonNil(a.Models))
	sortOrder := a.SortOrder
	if sortOrder <= 0 {
		var maxOrder int
		if err := s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM agents`).Scan(&maxOrder); err == nil && maxOrder > 0 {
			sortOrder = maxOrder + 1
		}
	}
	result, err := s.db.Exec(`
		INSERT INTO agents (id, name, backend, command, args_json, env_json, icon, specialty, default_model, default_effort, models_json, system_prompt, enabled, builtin, admin_only, sort_order, relay_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))
		ON CONFLICT(id) DO UPDATE SET
			relay_id=excluded.relay_id, name=excluded.name, backend=excluded.backend, command=excluded.command,
			args_json=excluded.args_json, env_json=excluded.env_json, icon=excluded.icon,
			specialty=excluded.specialty, default_model=excluded.default_model,
			default_effort=excluded.default_effort, models_json=excluded.models_json,
			system_prompt=excluded.system_prompt, enabled=excluded.enabled, admin_only=excluded.admin_only, updated_at=CURRENT_TIMESTAMP
		WHERE NOT ?`,
		a.ID, a.Name, a.Backend, a.Command, string(argsJSON), string(envJSON),
		a.Icon, a.Specialty, a.DefaultModel, a.DefaultEffort, string(modelsJSON),
		a.SystemPrompt, b2i(a.Enabled), b2i(a.Builtin), b2i(a.AdminOnly), sortOrder, a.RelayID, createOnly,
	)
	if err == nil && createOnly {
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return errors.New("代理 ID 已存在，请换一个")
		}
	}
	return err
}

// ReorderAgents persists the display order of agents in a single transaction.
// Valid IDs in ids are placed first in the requested order; any remaining agents
// retain their current relative order afterward.
func (s *ControlStore) ReorderAgents(ids []string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT id FROM agents ORDER BY sort_order ASC, builtin DESC, name ASC, id ASC`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	var existingOrder []string
	existingSet := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return err
		}
		existingOrder = append(existingOrder, id)
		existingSet[id] = true
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := rows.Err(); err != nil {
		_ = tx.Rollback()
		return err
	}

	finalOrder := make([]string, 0, len(existingOrder))
	seen := make(map[string]bool, len(existingOrder))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || !existingSet[id] || seen[id] {
			continue
		}
		seen[id] = true
		finalOrder = append(finalOrder, id)
	}
	for _, id := range existingOrder {
		if !seen[id] {
			finalOrder = append(finalOrder, id)
		}
	}

	stmt, err := tx.Prepare(`UPDATE agents SET sort_order = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for idx, id := range finalOrder {
		if _, err := stmt.Exec(idx+1, id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *ControlStore) ListAgents() ([]*AgentRecord, error) {
	rows, err := s.db.Query(`SELECT id, name, backend, command, args_json, env_json, icon, specialty, default_model, default_effort, models_json, system_prompt, enabled, builtin, admin_only, sort_order, COALESCE(relay_id,'') FROM agents ORDER BY sort_order ASC, builtin DESC, name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*AgentRecord
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *ControlStore) GetAgent(id string) (*AgentRecord, error) {
	return scanAgent(s.db.QueryRow(`SELECT id, name, backend, command, args_json, env_json, icon, specialty, default_model, default_effort, models_json, system_prompt, enabled, builtin, admin_only, sort_order, COALESCE(relay_id,'') FROM agents WHERE id = ?`, id))
}

func (s *ControlStore) DeleteAgent(id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM user_agent_defaults WHERE agent_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM agents WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *ControlStore) GetUserAgentDefault(userID int64, agentID string) (*UserAgentDefault, error) {
	agentID = strings.TrimSpace(agentID)
	if userID <= 0 || agentID == "" {
		return nil, ErrNotFound
	}
	var m, e sql.NullString
	err := s.db.QueryRow(
		`SELECT default_model, default_effort FROM user_agent_defaults WHERE user_id = ? AND agent_id = ?`,
		userID, agentID,
	).Scan(&m, &e)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := &UserAgentDefault{UserID: userID, AgentID: agentID}
	if m.Valid {
		v := m.String
		out.DefaultModel = &v
	}
	if e.Valid {
		v := e.String
		out.DefaultEffort = &v
	}
	return out, nil
}

func (s *ControlStore) ListUserAgentDefaults(userID int64) (map[string]*UserAgentDefault, error) {
	out := make(map[string]*UserAgentDefault)
	if userID <= 0 {
		return out, nil
	}
	rows, err := s.db.Query(
		`SELECT agent_id, default_model, default_effort FROM user_agent_defaults WHERE user_id = ?`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var agentID string
		var m, e sql.NullString
		if err := rows.Scan(&agentID, &m, &e); err != nil {
			return nil, err
		}
		rec := &UserAgentDefault{UserID: userID, AgentID: agentID}
		if m.Valid {
			v := m.String
			rec.DefaultModel = &v
		}
		if e.Valid {
			v := e.String
			rec.DefaultEffort = &v
		}
		out[agentID] = rec
	}
	return out, rows.Err()
}

func (s *ControlStore) SetUserAgentDefault(userID int64, agentID string, defaultModel, defaultEffort *string) (*UserAgentDefault, error) {
	agentID = strings.TrimSpace(agentID)
	if userID <= 0 || agentID == "" {
		return nil, errors.New("user id and agent id required")
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()

	var curModel, curEffort sql.NullString
	err := s.db.QueryRow(
		`SELECT default_model, default_effort FROM user_agent_defaults WHERE user_id = ? AND agent_id = ?`,
		userID, agentID,
	).Scan(&curModel, &curEffort)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if defaultModel != nil {
		curModel = sql.NullString{String: strings.TrimSpace(*defaultModel), Valid: true}
	}
	if defaultEffort != nil {
		curEffort = sql.NullString{String: strings.TrimSpace(*defaultEffort), Valid: true}
	}
	_, err = s.db.Exec(`
		INSERT INTO user_agent_defaults (user_id, agent_id, default_model, default_effort, updated_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, agent_id) DO UPDATE SET
			default_model = excluded.default_model,
			default_effort = excluded.default_effort,
			updated_at = CURRENT_TIMESTAMP`,
		userID, agentID, curModel, curEffort,
	)
	if err != nil {
		return nil, err
	}
	out := &UserAgentDefault{UserID: userID, AgentID: agentID}
	if curModel.Valid {
		v := curModel.String
		out.DefaultModel = &v
	}
	if curEffort.Valid {
		v := curEffort.String
		out.DefaultEffort = &v
	}
	return out, nil
}

func (s *ControlStore) UpsertPricing(p *PricingRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO model_pricing (model_pattern, input_per_m_usd, output_per_m_usd, cache_per_m_usd, per_turn_usd)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(model_pattern) DO UPDATE SET
			input_per_m_usd=excluded.input_per_m_usd, output_per_m_usd=excluded.output_per_m_usd,
			cache_per_m_usd=excluded.cache_per_m_usd, per_turn_usd=excluded.per_turn_usd, updated_at=CURRENT_TIMESTAMP`,
		p.ModelPattern, p.InputPerM, p.OutputPerM, p.CachePerM, p.PerTurn,
	)
	return err
}

func (s *ControlStore) UpsertPricingBatch(list []*PricingRecord) error {
	if len(list) == 0 {
		return nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO model_pricing (model_pattern, input_per_m_usd, output_per_m_usd, cache_per_m_usd, per_turn_usd)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(model_pattern) DO UPDATE SET
			input_per_m_usd=excluded.input_per_m_usd, output_per_m_usd=excluded.output_per_m_usd,
			cache_per_m_usd=excluded.cache_per_m_usd, per_turn_usd=excluded.per_turn_usd, updated_at=CURRENT_TIMESTAMP`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, p := range list {
		if p == nil || strings.TrimSpace(p.ModelPattern) == "" {
			continue
		}
		if _, err := stmt.Exec(strings.TrimSpace(p.ModelPattern), p.InputPerM, p.OutputPerM, p.CachePerM, p.PerTurn); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *ControlStore) DeletePricing(modelPattern string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM model_pricing WHERE model_pattern = ?`, strings.TrimSpace(modelPattern))
	return err
}

func (s *ControlStore) ListPricing() ([]*PricingRecord, error) {
	rows, err := s.db.Query(`SELECT model_pattern, input_per_m_usd, output_per_m_usd, cache_per_m_usd, per_turn_usd FROM model_pricing ORDER BY model_pattern ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*PricingRecord
	for rows.Next() {
		p := &PricingRecord{}
		if err := rows.Scan(&p.ModelPattern, &p.InputPerM, &p.OutputPerM, &p.CachePerM, &p.PerTurn); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func normalizeModelIDForPricing(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, ".", "-")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

// MatchPricing finds the best matching pricing rule for a model name using exact,
// normalized (`.`/`_` -> `-` and provider/model suffix), wildcard prefix, substring, or `*` fallback.
func MatchPricing(model string, rules []*PricingRecord) *PricingRecord {
	if len(rules) == 0 {
		return nil
	}
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	normModel := normalizeModelIDForPricing(model)
	shortNormModel := normModel
	if slash := strings.LastIndexByte(normModel, '/'); slash >= 0 {
		shortNormModel = normModel[slash+1:]
	}
	var wildcardRule *PricingRecord
	var bestMatch *PricingRecord
	bestLen := 0

	for _, r := range rules {
		if r == nil {
			continue
		}
		pat := strings.ToLower(strings.TrimSpace(r.ModelPattern))
		if pat == "" {
			continue
		}
		if pat == "*" {
			wildcardRule = r
			continue
		}
		if strings.HasSuffix(pat, "*") {
			prefix := strings.TrimSuffix(pat, "*")
			normPrefix := normalizeModelIDForPricing(prefix)
			if lowerModel != "" && (strings.HasPrefix(lowerModel, prefix) || strings.HasPrefix(normModel, normPrefix) || strings.HasPrefix(shortNormModel, normPrefix)) && len(normPrefix) > bestLen {
				bestMatch = r
				bestLen = len(normPrefix)
			}
			continue
		}
		normPat := normalizeModelIDForPricing(pat)
		if lowerModel != "" && (pat == lowerModel || normPat == normModel || normPat == shortNormModel) {
			return r
		}
		if normModel != "" && (strings.Contains(lowerModel, pat) || strings.Contains(normModel, normPat)) && len(normPat) > bestLen {
			bestMatch = r
			bestLen = len(normPat)
		}
	}
	if bestMatch != nil {
		return bestMatch
	}
	return wildcardRule
}

// EstimateCostUSD computes turn cost from model_pricing rules.
func (s *ControlStore) EstimateCostUSD(model string, inputTokens, outputTokens int64) float64 {
	return s.EstimateCostWithCacheUSD(model, inputTokens, outputTokens, 0)
}

// EstimateCostWithCacheUSD computes turn cost accounting for cached input tokens.
func (s *ControlStore) EstimateCostWithCacheUSD(model string, inputTokens, outputTokens, cachedReadTokens int64) float64 {
	cost, _ := s.QuoteUsageUSD(model, inputTokens, outputTokens, cachedReadTokens)
	return cost
}

// QuoteUsageUSD distinguishes unpriced usage from an explicitly free price.
func (s *ControlStore) QuoteUsageUSD(model string, inputTokens, outputTokens, cachedReadTokens int64) (float64, bool) {
	if strings.TrimSpace(model) == "" || inputTokens < 0 || outputTokens < 0 || (inputTokens == 0 && outputTokens == 0) {
		return 0, false
	}
	rules, err := s.ListPricing()
	if err != nil {
		return 0, false
	}
	matched := MatchPricing(model, rules)
	if matched == nil {
		return 0, false
	}
	cachedReadTokens = min(inputTokens, max(0, cachedReadTokens))
	uncachedInput := inputTokens - cachedReadTokens
	cacheRate := matched.CachePerM
	if cacheRate <= 0 && matched.InputPerM > 0 {
		cacheRate = matched.InputPerM * 0.1
	}
	return matched.PerTurn +
		(float64(uncachedInput)*matched.InputPerM+
			float64(outputTokens)*matched.OutputPerM+
			float64(cachedReadTokens)*cacheRate)/1_000_000.0, true
}

type rowScanner interface{ Scan(dest ...any) error }

func scanUser(r rowScanner) (*UserRecord, error) {
	u := &UserRecord{}
	var disabled, privacyEnabled int
	var ag, md string
	if err := r.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.DisplayName, &u.Role, &disabled, &u.WorkspaceRoot, &u.SkillsRoot, &ag, &md, &u.QuotaLimit2h, &u.QuotaLimitDay, &privacyEnabled, &u.CreatedAt, &u.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.Disabled = disabled != 0
	u.PrivacyEnabled = privacyEnabled != 0
	_ = json.Unmarshal([]byte(ag), &u.AllowedAgents)
	_ = json.Unmarshal([]byte(md), &u.AllowedModels)
	return u, nil
}

func scanAgent(r rowScanner) (*AgentRecord, error) {
	a := &AgentRecord{}
	var argsJSON, envJSON, modelsJSON string
	var enabled, builtin, adminOnly int
	if err := r.Scan(&a.ID, &a.Name, &a.Backend, &a.Command, &argsJSON, &envJSON, &a.Icon, &a.Specialty, &a.DefaultModel, &a.DefaultEffort, &modelsJSON, &a.SystemPrompt, &enabled, &builtin, &adminOnly, &a.SortOrder, &a.RelayID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Enabled = enabled != 0
	a.Builtin = builtin != 0
	a.AdminOnly = adminOnly != 0
	_ = json.Unmarshal([]byte(argsJSON), &a.Args)
	_ = json.Unmarshal([]byte(envJSON), &a.Env)
	_ = json.Unmarshal([]byte(modelsJSON), &a.Models)
	return a, nil
}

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

func (s *ControlStore) GetSystemSetting(key string) (string, bool, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM system_settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *ControlStore) SetSystemSetting(key, value string) error {
	return s.SetSystemSettings(map[string]string{key: value})
}

// SetSystemSettings persists multiple system settings atomically in a single transaction.
func (s *ControlStore) SetSystemSettings(settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}
	keys := make([]string, 0, len(settings))
	normalized := make(map[string]string, len(settings))
	for rawKey, val := range settings {
		k := strings.TrimSpace(rawKey)
		if k == "" {
			return errors.New("system setting key required")
		}
		if _, exists := normalized[k]; !exists {
			keys = append(keys, k)
		}
		normalized[k] = val
	}
	sort.Strings(keys)

	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO system_settings (key, value, updated_at)
		VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = CURRENT_TIMESTAMP
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, k := range keys {
		if _, err := stmt.Exec(k, normalized[k]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *ControlStore) ListSystemSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM system_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *ControlStore) UpsertRelayProfile(p *RelayProfile) error {
	if p == nil || strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.BaseURL) == "" {
		return errors.New("relay id and baseUrl required")
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	id := strings.TrimSpace(p.ID)
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = id
	}
	baseURL := strings.TrimSpace(p.BaseURL)
	apiKey := strings.TrimSpace(p.APIKey)
	provider := strings.TrimSpace(p.Provider)
	if provider == "" {
		provider = "codex"
	}
	var existingKey, oldProvider, oldURL string
	err := s.db.QueryRow(`SELECT api_key, provider, base_url FROM relay_profiles WHERE id = ?`, id).Scan(&existingKey, &oldProvider, &oldURL)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && (oldProvider != provider || (oldURL != baseURL && (apiKey == "" || provider == "claude"))) {
		return errors.New("中转协议或地址已变化，请新建中转站")
	}
	if apiKey == "" {
		apiKey = existingKey
	}
	if apiKey == "" {
		return errors.New("中转站需要密钥")
	}
	_, err = s.db.Exec(`
		INSERT INTO relay_profiles (id, name, base_url, api_key, provider)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			base_url = excluded.base_url,
			api_key = CASE WHEN excluded.api_key != '' THEN excluded.api_key ELSE relay_profiles.api_key END,
			provider = excluded.provider,
			updated_at = CURRENT_TIMESTAMP`,
		id, name, baseURL, apiKey, provider,
	)
	if err == nil {
		p.ID = id
		p.Name = name
		p.BaseURL = baseURL
		p.APIKey = apiKey
		p.Provider = provider
	}
	return err
}

func (s *ControlStore) GetRelayProfile(id string) (*RelayProfile, error) {
	p := &RelayProfile{}
	err := s.db.QueryRow(`SELECT id, name, base_url, api_key, provider, created_at, updated_at FROM relay_profiles WHERE id = ?`, strings.TrimSpace(id)).
		Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.Provider, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ControlStore) ListRelayProfiles() ([]*RelayProfile, error) {
	rows, err := s.db.Query(`SELECT id, name, base_url, api_key, provider, created_at, updated_at FROM relay_profiles ORDER BY created_at ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RelayProfile
	for rows.Next() {
		p := &RelayProfile{}
		if err := rows.Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.Provider, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *ControlStore) DeleteRelayProfile(id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var used bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE relay_id=?)`, strings.TrimSpace(id)).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("请先为使用此中转站的代理切换连接")
	}
	_, err := s.db.Exec(`DELETE FROM relay_profiles WHERE id = ?`, strings.TrimSpace(id))
	return err
}

func normalizeMCPTransport(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "http":
		return "http"
	case "sse":
		return "sse"
	default:
		return "stdio"
	}
}

func dedupCleanStrings(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func scanMCPServer(r rowScanner) (*MCPServerRecord, error) {
	m := &MCPServerRecord{}
	var argsJSON, headersJSON, envJSON, agentIDsJSON string
	var enabled, applyToAll int
	if err := r.Scan(
		&m.ID, &m.Name, &m.Transport, &m.Command, &argsJSON, &m.URL,
		&headersJSON, &envJSON, &enabled, &applyToAll, &agentIDsJSON,
		&m.CreatedAt, &m.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	m.Transport = normalizeMCPTransport(m.Transport)
	m.Enabled = enabled != 0
	m.ApplyToAll = applyToAll != 0
	_ = json.Unmarshal([]byte(argsJSON), &m.Args)
	_ = json.Unmarshal([]byte(headersJSON), &m.Headers)
	_ = json.Unmarshal([]byte(envJSON), &m.Env)
	_ = json.Unmarshal([]byte(agentIDsJSON), &m.AgentIDs)
	m.Args = nonNil(m.Args)
	m.Headers = nonNilMap(m.Headers)
	m.Env = nonNilMap(m.Env)
	m.AgentIDs = nonNil(m.AgentIDs)
	return m, nil
}

func (s *ControlStore) UpsertMCPServer(m *MCPServerRecord) error {
	if m == nil || strings.TrimSpace(m.ID) == "" {
		return errors.New("mcp server id required")
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	id := strings.TrimSpace(m.ID)
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = id
	}
	transport := normalizeMCPTransport(m.Transport)
	args := nonNil(m.Args)
	agentIDs := dedupCleanStrings(m.AgentIDs)
	headers := nonNilMap(m.Headers)
	env := nonNilMap(m.Env)
	argsJSON, _ := json.Marshal(args)
	headersJSON, _ := json.Marshal(headers)
	envJSON, _ := json.Marshal(env)
	agentIDsJSON, _ := json.Marshal(agentIDs)
	_, err := s.db.Exec(`
		INSERT INTO mcp_servers (id, name, transport, command, args_json, url, headers_json, env_json, enabled, apply_to_all, agent_ids_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			transport = excluded.transport,
			command = excluded.command,
			args_json = excluded.args_json,
			url = excluded.url,
			headers_json = excluded.headers_json,
			env_json = excluded.env_json,
			enabled = excluded.enabled,
			apply_to_all = excluded.apply_to_all,
			agent_ids_json = excluded.agent_ids_json,
			updated_at = CURRENT_TIMESTAMP`,
		id, name, transport, strings.TrimSpace(m.Command), string(argsJSON), strings.TrimSpace(m.URL),
		string(headersJSON), string(envJSON), b2i(m.Enabled), b2i(m.ApplyToAll), string(agentIDsJSON),
	)
	if err == nil {
		m.ID = id
		m.Name = name
		m.Transport = transport
		m.Args = args
		m.AgentIDs = agentIDs
		m.Headers = headers
		m.Env = env
	}
	return err
}

func (s *ControlStore) GetMCPServer(id string) (*MCPServerRecord, error) {
	return scanMCPServer(s.db.QueryRow(`
		SELECT id, name, transport, command, args_json, url, headers_json, env_json, enabled, apply_to_all, agent_ids_json, created_at, updated_at
		FROM mcp_servers WHERE id = ?`, strings.TrimSpace(id)))
}

func (s *ControlStore) ListMCPServers() ([]*MCPServerRecord, error) {
	rows, err := s.db.Query(`
		SELECT id, name, transport, command, args_json, url, headers_json, env_json, enabled, apply_to_all, agent_ids_json, created_at, updated_at
		FROM mcp_servers ORDER BY created_at ASC, name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MCPServerRecord
	for rows.Next() {
		rec, err := scanMCPServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ControlStore) ListMCPServersForAgent(agentID string) ([]*MCPServerRecord, error) {
	all, err := s.ListMCPServers()
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(agentID)
	out := make([]*MCPServerRecord, 0, len(all))
	for _, rec := range all {
		if rec == nil || !rec.Enabled {
			continue
		}
		if rec.ApplyToAll {
			out = append(out, rec)
			continue
		}
		for _, id := range rec.AgentIDs {
			if strings.EqualFold(id, target) {
				out = append(out, rec)
				break
			}
		}
	}
	return out, nil
}

func (s *ControlStore) DeleteMCPServer(id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM mcp_servers WHERE id = ?`, strings.TrimSpace(id))
	return err
}

func (s *ControlStore) RemoveAgentFromMCPServers(agentID string) error {
	target := strings.TrimSpace(agentID)
	if target == "" {
		return nil
	}
	list, err := s.ListMCPServers()
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	for _, rec := range list {
		if rec == nil || len(rec.AgentIDs) == 0 {
			continue
		}
		filtered := make([]string, 0, len(rec.AgentIDs))
		changed := false
		for _, id := range rec.AgentIDs {
			if strings.EqualFold(strings.TrimSpace(id), target) {
				changed = true
				continue
			}
			filtered = append(filtered, id)
		}
		if !changed {
			continue
		}
		raw, _ := json.Marshal(filtered)
		if _, err := s.db.Exec(`UPDATE mcp_servers SET agent_ids_json = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, string(raw), rec.ID); err != nil {
			return err
		}
	}
	return nil
}
