package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

const mcpSelectColumns = `id, name, transport, command, args_json, url, headers_json, env_json, enabled, apply_to_all, agent_ids_json, created_at, updated_at`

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
	return scanMCPServer(s.db.QueryRow(
		`SELECT `+mcpSelectColumns+` FROM mcp_servers WHERE id = ?`,
		strings.TrimSpace(id),
	))
}

func (s *ControlStore) ListMCPServers() ([]*MCPServerRecord, error) {
	rows, err := s.db.Query(`SELECT ` + mcpSelectColumns + ` FROM mcp_servers ORDER BY created_at ASC, name ASC, id ASC`)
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
	s.wmu.Lock()
	defer s.wmu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT ` + mcpSelectColumns + ` FROM mcp_servers ORDER BY created_at ASC, name ASC, id ASC`)
	if err != nil {
		return err
	}
	var list []*MCPServerRecord
	for rows.Next() {
		rec, err := scanMCPServer(rows)
		if err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, rec)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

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
		raw, err := json.Marshal(filtered)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE mcp_servers SET agent_ids_json = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, string(raw), rec.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
