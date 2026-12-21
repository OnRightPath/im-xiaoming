package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

const agentSelectColumns = `id, name, backend, command, args_json, env_json, icon, specialty, default_model, default_effort, models_json, system_prompt, enabled, builtin, admin_only, sort_order, COALESCE(relay_id,'')`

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
	rows, err := s.db.Query(`SELECT ` + agentSelectColumns + ` FROM agents ORDER BY sort_order ASC, builtin DESC, name ASC, id ASC`)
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
	return scanAgent(s.db.QueryRow(`SELECT `+agentSelectColumns+` FROM agents WHERE id = ?`, id))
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
