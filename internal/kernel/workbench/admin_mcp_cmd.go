package workbench

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

// ListAdminMCPViews returns all configured MCP servers with write-only secret keys redacted.
func (s *Service) ListAdminMCPViews() []store.AdminMCPServerView {
	list, err := s.control.ListMCPServers()
	if err != nil || len(list) == 0 {
		return []store.AdminMCPServerView{}
	}
	out := make([]store.AdminMCPServerView, 0, len(list))
	for _, rec := range list {
		out = append(out, rec.ToAdmin())
	}
	return out
}

func (s *Service) adminMCPUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID          string            `json:"id"`
		Name        string            `json:"name"`
		Transport   string            `json:"transport"`
		Command     string            `json:"command"`
		Args        []string          `json:"args"`
		URL         string            `json:"url"`
		Headers     map[string]string `json:"headers"`
		HeaderSet   map[string]string `json:"headerSet"`
		HeaderUnset []string          `json:"headerUnset"`
		Env         map[string]string `json:"env"`
		EnvSet      map[string]string `json:"envSet"`
		EnvUnset    []string          `json:"envUnset"`
		Enabled     *bool             `json:"enabled"`
		ApplyToAll  *bool             `json:"applyToAll"`
		AgentIDs    []string          `json:"agentIds"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	id, err := validateIdent(p.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: MCP ID 仅限字母数字._-", policy.ErrInvalidInput)
	}
	if strings.EqualFold(id, "im-xiaoming") {
		return nil, fmt.Errorf("%w: im-xiaoming 为内核保留 MCP 服务名", policy.ErrInvalidInput)
	}

	existing, _ := s.control.GetMCPServer(id)
	transport := strings.ToLower(strings.TrimSpace(p.Transport))
	if transport == "" && existing != nil {
		transport = existing.Transport
	}
	if transport == "" {
		transport = "stdio"
	}
	if transport != "stdio" && transport != "http" && transport != "sse" {
		return nil, fmt.Errorf("%w: transport must be stdio, http, or sse", policy.ErrInvalidInput)
	}

	rec := store.MCPServerRecord{
		ID:         id,
		Name:       strings.TrimSpace(p.Name),
		Transport:  transport,
		Command:    strings.TrimSpace(p.Command),
		Args:       p.Args,
		URL:        strings.TrimSpace(p.URL),
		Enabled:    true,
		ApplyToAll: true,
		AgentIDs:   p.AgentIDs,
	}
	var existingHeaders, existingEnv map[string]string
	if existing != nil {
		rec.Enabled = existing.Enabled
		rec.ApplyToAll = existing.ApplyToAll
		if rec.Name == "" {
			rec.Name = existing.Name
		}
		if rec.Args == nil {
			rec.Args = existing.Args
		}
		if rec.AgentIDs == nil {
			rec.AgentIDs = existing.AgentIDs
		}
		existingHeaders = existing.Headers
		existingEnv = existing.Env
	}
	if p.Enabled != nil {
		rec.Enabled = *p.Enabled
	}
	if p.ApplyToAll != nil {
		rec.ApplyToAll = *p.ApplyToAll
	}
	if rec.Name == "" {
		rec.Name = rec.ID
	}

	if transport == "stdio" {
		if rec.Command == "" {
			return nil, fmt.Errorf("%w: stdio 类型必须填写可执行命令", policy.ErrInvalidInput)
		}
		rec.URL = ""
	} else {
		u, err := url.Parse(rec.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return nil, fmt.Errorf("%w: http/sse 类型必须填写有效的 http(s) 地址", policy.ErrInvalidInput)
		}
		rec.Command = ""
		rec.Args = []string{}
	}

	mergedHeaders, err := applySecretMapPatch(existingHeaders, p.Headers, p.HeaderSet, p.HeaderUnset)
	if err != nil {
		return nil, err
	}
	mergedEnv, err := applySecretMapPatch(existingEnv, p.Env, p.EnvSet, p.EnvUnset)
	if err != nil {
		return nil, err
	}
	rec.Headers = mergedHeaders
	rec.Env = mergedEnv

	if err := s.control.UpsertMCPServer(&rec); err != nil {
		return nil, err
	}
	if s.sysRuntime != nil {
		s.sysRuntime.EvictIdleNow()
	}
	return map[string]any{
		"ok":         true,
		"mcp":        rec.ToAdmin(),
		"mcpServers": s.ListAdminMCPViews(),
	}, nil
}

func (s *Service) adminMCPDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: mcp id required", policy.ErrInvalidInput)
	}
	if err := s.control.DeleteMCPServer(p.ID); err != nil {
		return nil, err
	}
	if s.sysRuntime != nil {
		s.sysRuntime.EvictIdleNow()
	}
	return map[string]any{
		"ok":         true,
		"mcpServers": s.ListAdminMCPViews(),
	}, nil
}
