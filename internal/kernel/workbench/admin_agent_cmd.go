package workbench

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) ListIsolatedProfiles() []isolated.Profile {
	if s.isolatedRuntime == nil {
		return []isolated.Profile{}
	}
	return s.isolatedRuntime.IsolatedProfiles()
}

var secretCloneEnvRe = regexp.MustCompile(`(?i)(_API_KEY|_AUTH_TOKEN|_ACCESS_TOKEN|_TOKEN|_SECRET_KEY|_PASSWORD)$`)

func cloneStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// applySecretMapPatch merges full override or incremental set/unset updates into an existing
// write-only key/value map (such as Agent Env or MCP Env/Headers) while validating key hygiene.
func applySecretMapPatch(existing, fullOverride, setMap map[string]string, unsetKeys []string) (map[string]string, error) {
	var out map[string]string
	if fullOverride != nil {
		out = make(map[string]string, len(fullOverride))
		for rawK, v := range fullOverride {
			k := strings.TrimSpace(rawK)
			if k == "" || len(k) > 128 || strings.ContainsAny(k, "=\x00\r\n") || strings.ContainsRune(v, 0) {
				return nil, fmt.Errorf("%w: invalid environment/header key %q", policy.ErrInvalidInput, rawK)
			}
			out[k] = v
		}
	} else {
		out = cloneStringMap(existing)
	}
	for _, rawK := range unsetKeys {
		k := strings.TrimSpace(rawK)
		if k != "" {
			delete(out, k)
		}
	}
	for rawK, v := range setMap {
		k := strings.TrimSpace(rawK)
		if k == "" || len(k) > 128 || strings.ContainsAny(k, "=\x00\r\n") || strings.ContainsRune(v, 0) {
			return nil, fmt.Errorf("%w: invalid environment/header key %q", policy.ErrInvalidInput, rawK)
		}
		out[k] = v
	}
	return out, nil
}

func (s *Service) evictAgentRuntime(agentID string, includeInFlight bool) int {
	if s.agentRuntime != nil {
		return s.agentRuntime.EvictAgent(agentID, includeInFlight)
	}
	return 0
}

func (s *Service) invalidateQuota(agentID string) {
	if s.quotaInvalidate != nil {
		s.quotaInvalidate(agentID)
	}
}

func (s *Service) agentHomesRoot() string {
	if hi, ok := s.agentAuth.(AgentHomeInspector); ok {
		if dir := strings.TrimSpace(hi.AgentHomesDir()); dir != "" {
			return dir
		}
	}
	if strings.TrimSpace(s.cfg.DataDir) != "" {
		return filepath.Join(s.cfg.DataDir, "agent-homes")
	}
	return ""
}

// EnrichAdminAgentView decorates an AdminAgentView with auth quick-state, executable check,
// live pool statistics, last launch/probe error, and isolated home flag.
func (s *Service) EnrichAdminAgentView(tc *tenant.Context, ag *store.AgentRecord, poolStats map[string]acp.AgentRuntimeStats) store.AdminAgentView {
	view := ag.ToAdmin()
	if s.agentAuth != nil {
		view.AuthState, view.AuthDetail, view.CanManageAuth = s.agentAuth.QuickState(tc, ag)
		if hi, ok := s.agentAuth.(AgentHomeInspector); ok {
			view.HasIsolatedHome = hi.HasIsolatedHome(ag)
		}
	}
	if ag.IsIsolated() {
		_, view.CommandFound = acp.ResolveExecutable("docker")
	} else {
		_, view.CommandFound = acp.ResolveExecutable(ag.Command)
	}
	if poolStats == nil && s.agentRuntime != nil {
		poolStats = s.agentRuntime.AgentPoolStats()
	}
	if st, ok := poolStats[ag.ID]; ok {
		view.ActiveConns = st.ActiveConns
		view.InFlightConns = st.InFlightConns
		view.LastError = st.LastError
	}
	return view
}

// ListAdminAgentViews returns all agents enriched with live runtime & auth diagnostics.
func (s *Service) ListAdminAgentViews(tc *tenant.Context) ([]store.AdminAgentView, error) {
	list, err := s.control.ListAgents()
	if err != nil {
		return nil, err
	}
	var poolStats map[string]acp.AgentRuntimeStats
	if s.agentRuntime != nil {
		poolStats = s.agentRuntime.AgentPoolStats()
	}
	out := make([]store.AdminAgentView, 0, len(list))
	for _, ag := range list {
		out = append(out, s.EnrichAdminAgentView(tc, ag, poolStats))
	}
	return out, nil
}

func (s *Service) adminIsolatedProfileUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	if s.isolatedRuntime == nil {
		return nil, fmt.Errorf("%w: 隔离代理运行时不可用", policy.ErrInvalidInput)
	}
	var p isolated.Profile
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: 隔离代理 ID 必填", policy.ErrInvalidInput)
	}
	p.ID = strings.TrimSpace(p.ID)
	p.Image = strings.TrimSpace(p.Image)
	p.SSH = strings.TrimSpace(p.SSH)
	p.SOCKS = strings.TrimSpace(p.SOCKS)
	p.Credential = strings.TrimSpace(p.Credential)
	// Derive inactive choices from the last saved version, never from a client.
	s.systemUpdateMu.Lock()
	defer s.systemUpdateMu.Unlock()
	profiles := s.isolatedRuntime.IsolatedProfiles()
	index := slices.IndexFunc(profiles, func(existing isolated.Profile) bool { return existing.ID == p.ID })
	if index < 0 {
		return nil, fmt.Errorf("%w: 隔离代理配置不存在", policy.ErrNotFound)
	}
	current := profiles[index]
	p.KVM = current.KVM
	if current.KVM != nil && (p.SSH != current.SSH || p.Image != current.Image || !slices.Equal(p.Command, current.Command)) {
		return nil, fmt.Errorf("%w: KVM 启动参数由部署清单管理", policy.ErrInvalidInput)
	}
	p.Name = current.Name
	p.Paused = isolated.PausedOptions{}
	if p.SSH == "" {
		p.Paused.SSH = cmp.Or(current.SSH, current.Paused.SSH)
	}
	if p.Credential == "" {
		p.Paused.Credential = cmp.Or(current.Credential, current.Paused.Credential)
	}
	if p.SOCKS == "" {
		p.Paused.SOCKS, p.Paused.Hosts = current.SOCKS, current.Hosts
		if current.SOCKS == "" {
			p.Paused.SOCKS, p.Paused.Hosts = current.Paused.SOCKS, current.Paused.Hosts
		}
	}
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("%w: 隔离代理配置无效: %v", policy.ErrInvalidInput, err)
	}
	evicted := 0
	if p.Image != current.Image || !slices.Equal(p.Command, current.Command) || p.SSH != current.SSH ||
		p.SOCKS != current.SOCKS || !slices.Equal(p.Hosts, current.Hosts) || p.Credential != current.Credential {
		var err error
		evicted, err = s.isolatedRuntime.UpdateIsolatedProfile(p)
		if err != nil {
			return nil, fmt.Errorf("保存隔离代理配置失败: %w", err)
		}
		profiles[index] = p
	}
	return map[string]any{
		"ok":                 true,
		"profile":            p,
		"profiles":           profiles,
		"evictedConnections": evicted,
	}, nil
}

func (s *Service) adminAgentUpsert(tc *tenant.Context, raw json.RawMessage, create bool) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		RelayID       *string           `json:"relayId"`
		SandboxID     string            `json:"sandboxId"`
		ID            string            `json:"id"`
		Name          string            `json:"name"`
		Backend       string            `json:"backend"`
		Command       string            `json:"command"`
		Args          []string          `json:"args"`
		Env           map[string]string `json:"env"`
		EnvSet        map[string]string `json:"envSet"`
		EnvUnset      []string          `json:"envUnset"`
		Icon          string            `json:"icon"`
		Specialty     string            `json:"specialty"`
		DefaultModel  string            `json:"defaultModel"`
		DefaultEffort string            `json:"defaultEffort"`
		Models        []string          `json:"models"`
		SystemPrompt  string            `json:"systemPrompt"`
		Enabled       *bool             `json:"enabled"`
		AdminOnly     *bool             `json:"adminOnly"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" || (strings.TrimSpace(p.Command) == "" && p.SandboxID == "") {
		return nil, fmt.Errorf("%w: agent id and command required", policy.ErrInvalidInput)
	}

	id := strings.TrimSpace(p.ID)
	existing, lookupErr := s.control.GetAgent(id)
	if lookupErr != nil && !errors.Is(lookupErr, store.ErrNotFound) {
		return nil, lookupErr
	}
	if existing != nil && create {
		return nil, fmt.Errorf("%w: 代理 ID 已存在，请换一个", policy.ErrInvalidInput)
	}
	if existing == nil {
		validID, err := validateIdent(id)
		if err != nil {
			return nil, fmt.Errorf("%w: 代理 ID 仅限字母数字._-", policy.ErrInvalidInput)
		}
		id = validID
	}

	var existingEnv map[string]string
	if existing != nil {
		existingEnv = existing.Env
	}
	mergedEnv, err := applySecretMapPatch(existingEnv, p.Env, p.EnvSet, p.EnvUnset)
	if err != nil {
		return nil, err
	}

	a := store.AgentRecord{
		ID:            id,
		Name:          strings.TrimSpace(p.Name),
		Backend:       strings.TrimSpace(p.Backend),
		Command:       strings.TrimSpace(p.Command),
		Args:          p.Args,
		Env:           mergedEnv,
		Icon:          strings.TrimSpace(p.Icon),
		Specialty:     strings.TrimSpace(p.Specialty),
		DefaultModel:  strings.TrimSpace(p.DefaultModel),
		DefaultEffort: strings.TrimSpace(p.DefaultEffort),
		Models:        p.Models,
		SystemPrompt:  p.SystemPrompt,
		Enabled:       true,
	}
	if existing != nil {
		a.RelayID = existing.RelayID
		a.Builtin = existing.Builtin
		a.Enabled = existing.Enabled
		a.AdminOnly = existing.AdminOnly
		a.SortOrder = existing.SortOrder
		if p.Args == nil {
			a.Args = existing.Args
		}
		if p.Models == nil {
			a.Models = existing.Models
		}
	}
	if p.Enabled != nil {
		a.Enabled = *p.Enabled
	}
	if p.AdminOnly != nil {
		a.AdminOnly = *p.AdminOnly
	}
	if a.Name == "" {
		a.Name = a.ID
	}
	if a.Backend == "" {
		a.Backend = "acp"
	}
	if p.RelayID != nil {
		a.RelayID = strings.TrimSpace(*p.RelayID)
	}
	if err := s.saveAgent(&a, existing, create, p.SandboxID); err != nil {
		return nil, err
	}
	s.evictAgentRuntime(a.ID, a.IsIsolated())
	s.invalidateQuota(a.ID)
	return map[string]any{"agent": s.EnrichAdminAgentView(tc, &a, nil)}, nil
}

func (s *Service) adminAgentDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: agent id required", policy.ErrInvalidInput)
	}
	id := strings.TrimSpace(p.ID)
	if existing, err := s.control.GetAgent(id); err == nil && existing != nil && existing.Builtin {
		return nil, fmt.Errorf("%w: builtin agent cannot be deleted", policy.ErrInvalidInput)
	}
	if err := s.control.DeleteAgent(id); err != nil {
		return nil, err
	}
	_ = s.control.RemoveAgentFromMCPServers(id)
	s.evictAgentRuntime(id, true)
	s.invalidateQuota(id)
	return map[string]any{"ok": true}, nil
}

func (s *Service) adminAgentReorder(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		IDs []string `json:"ids"`
	}
	if err := decodePayload(raw, &p); err != nil || len(p.IDs) == 0 {
		return nil, fmt.Errorf("%w: agent ids required", policy.ErrInvalidInput)
	}
	if err := s.control.ReorderAgents(p.IDs); err != nil {
		return nil, err
	}
	out, err := s.ListAdminAgentViews(tc)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "agents": out}, nil
}

func (s *Service) adminAgentClone(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		SourceID      string `json:"sourceId"`
		NewID         string `json:"newId"`
		Name          string `json:"name"`
		Mode          string `json:"mode"` // "isolated" | "persona"
		Specialty     string `json:"specialty"`
		DefaultModel  string `json:"defaultModel"`
		DefaultEffort string `json:"defaultEffort"`
		SystemPrompt  string `json:"systemPrompt"`
		AdminOnly     *bool  `json:"adminOnly"`
		Enabled       *bool  `json:"enabled"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	sourceID := strings.TrimSpace(p.SourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("%w: sourceId required", policy.ErrInvalidInput)
	}
	newID, err := validateIdent(p.NewID)
	if err != nil {
		return nil, fmt.Errorf("%w: 新代理 ID 仅限字母数字._-", policy.ErrInvalidInput)
	}
	if _, err := s.control.GetAgent(newID); err == nil {
		return nil, fmt.Errorf("%w: 代理 ID %q 已存在", policy.ErrInvalidInput, newID)
	}
	src, err := s.control.GetAgent(sourceID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: source agent not found", policy.ErrNotFound)
		}
		return nil, err
	}
	if src.IsIsolated() || src.RelayID != "" {
		return nil, fmt.Errorf("%w: 请为隔离代理配置独立运行环境", policy.ErrInvalidInput)
	}

	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode == "" {
		mode = "persona"
	}
	if mode != "isolated" && mode != "persona" {
		return nil, fmt.Errorf("%w: clone mode must be isolated or persona", policy.ErrInvalidInput)
	}

	cloned := store.AgentRecord{
		ID:            newID,
		Name:          strings.TrimSpace(p.Name),
		Backend:       src.Backend,
		Command:       src.Command,
		Args:          append([]string(nil), src.Args...),
		Icon:          src.Icon,
		Specialty:     src.Specialty,
		DefaultModel:  src.DefaultModel,
		DefaultEffort: src.DefaultEffort,
		Models:        append([]string(nil), src.Models...),
		SystemPrompt:  src.SystemPrompt,
		Enabled:       true,
		Builtin:       false,
		AdminOnly:     src.AdminOnly,
	}
	if cloned.Name == "" {
		cloned.Name = newID
	}
	if strings.TrimSpace(p.Specialty) != "" {
		cloned.Specialty = strings.TrimSpace(p.Specialty)
	}
	if strings.TrimSpace(p.DefaultModel) != "" {
		cloned.DefaultModel = strings.TrimSpace(p.DefaultModel)
	}
	if strings.TrimSpace(p.DefaultEffort) != "" {
		cloned.DefaultEffort = strings.TrimSpace(p.DefaultEffort)
	}
	if p.SystemPrompt != "" {
		cloned.SystemPrompt = p.SystemPrompt
	}

	if mode == "isolated" {
		homesRoot := s.agentHomesRoot()
		if homesRoot == "" {
			return nil, fmt.Errorf("%w: isolated agent homes directory unavailable", policy.ErrInvalidInput)
		}
		isolatedDir := filepath.Join(homesRoot, newID)
		if err := os.MkdirAll(isolatedDir, 0o700); err != nil {
			return nil, fmt.Errorf("create isolated home: %w", err)
		}
		env := make(map[string]string)
		for k, v := range src.Env {
			up := strings.ToUpper(strings.TrimSpace(k))
			if up == "CODEX_HOME" || up == "HOME" || up == "XDG_CONFIG_HOME" || up == "XDG_DATA_HOME" ||
				up == "XDG_CACHE_HOME" || up == "IM_XIAOMING_ISOLATED_HOME" || secretCloneEnvRe.MatchString(up) {
				continue
			}
			env[k] = v
		}
		if strings.EqualFold(src.Backend, "codex") {
			env["CODEX_HOME"] = isolatedDir
		} else {
			cfgDir := filepath.Join(isolatedDir, ".config")
			dataDir := filepath.Join(isolatedDir, ".local", "share")
			_ = os.MkdirAll(cfgDir, 0o700)
			_ = os.MkdirAll(dataDir, 0o700)
			env["HOME"] = isolatedDir
			env["XDG_CONFIG_HOME"] = cfgDir
			env["XDG_DATA_HOME"] = dataDir
			env["IM_XIAOMING_ISOLATED_HOME"] = isolatedDir
		}
		cloned.Env = env
		// Default isolated account clones to admin-only unless explicitly toggled.
		cloned.AdminOnly = true
	} else {
		cloned.Env = cloneStringMap(src.Env)
	}

	if p.AdminOnly != nil {
		cloned.AdminOnly = *p.AdminOnly
	}
	if p.Enabled != nil {
		cloned.Enabled = *p.Enabled
	}

	if err := s.control.CreateAgent(&cloned); err != nil {
		return nil, err
	}
	return map[string]any{"agent": s.EnrichAdminAgentView(tc, &cloned, nil)}, nil
}

func (s *Service) adminAgentRestart(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID    string `json:"id"`
		Force bool   `json:"force"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: agent id required", policy.ErrInvalidInput)
	}
	ag, err := s.control.GetAgent(strings.TrimSpace(p.ID))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: agent not found", policy.ErrNotFound)
		}
		return nil, err
	}
	evicted := s.evictAgentRuntime(ag.ID, p.Force)
	s.invalidateQuota(ag.ID)
	return map[string]any{
		"ok":                 true,
		"evictedConnections": evicted,
		"agent":              s.EnrichAdminAgentView(tc, ag, nil),
	}, nil
}

func (s *Service) adminAgentTest(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	if s.agentRuntime == nil {
		return nil, errors.New("agent runtime controller unavailable")
	}
	var p struct {
		ID       string            `json:"id"`
		Name     string            `json:"name"`
		Backend  string            `json:"backend"`
		Command  string            `json:"command"`
		Args     []string          `json:"args"`
		Env      map[string]string `json:"env"`
		EnvSet   map[string]string `json:"envSet"`
		EnvUnset []string          `json:"envUnset"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}

	var draft store.AgentRecord
	if id := strings.TrimSpace(p.ID); id != "" {
		if existing, err := s.control.GetAgent(id); err == nil && existing != nil {
			if (existing.RelayID != "" || existing.IsIsolated()) && (p.Command != "" || p.Backend != "" || p.Args != nil || p.Env != nil || len(p.EnvSet) > 0 || len(p.EnvUnset) > 0) {
				return nil, fmt.Errorf("%w: 请使用已保存的代理配置测试", policy.ErrInvalidInput)
			}
			draft = *existing
			draft.Args = append([]string(nil), existing.Args...)
			draft.Env = cloneStringMap(existing.Env)
		} else {
			draft.ID = id
		}
	}
	if strings.TrimSpace(p.Name) != "" {
		draft.Name = strings.TrimSpace(p.Name)
	}
	if strings.TrimSpace(p.Backend) != "" {
		draft.Backend = strings.TrimSpace(p.Backend)
	}
	if strings.TrimSpace(p.Command) != "" {
		draft.Command = strings.TrimSpace(p.Command)
	}
	if p.Args != nil {
		draft.Args = p.Args
	}
	if p.Env != nil || len(p.EnvSet) > 0 || len(p.EnvUnset) > 0 {
		mergedEnv, err := applySecretMapPatch(draft.Env, p.Env, p.EnvSet, p.EnvUnset)
		if err != nil {
			return nil, err
		}
		draft.Env = mergedEnv
	}
	if strings.TrimSpace(draft.Command) == "" {
		return nil, fmt.Errorf("%w: command required", policy.ErrInvalidInput)
	}
	if draft.Backend == "" {
		draft.Backend = "acp"
	}
	result := s.agentRuntime.TestAgent(ctx, tc, &draft, tc.WorkspaceRoot)
	return map[string]any{"result": result}, nil
}

func (s *Service) adminAgentDiscover(tc *tenant.Context) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	return map[string]any{
		"templates":  acp.ProviderCatalog(s.ListIsolatedProfiles()...),
		"discovered": acp.ScanHostAgents(s.control),
	}, nil
}

// saveAgent keeps runtime selection separate from identity. A sandbox binding
// is immutable: changing the execution boundary requires a new agent.
func (s *Service) saveAgent(a, existing *store.AgentRecord, create bool, sandboxID string) error {
	invalid := func(msg string) error { return fmt.Errorf("%w: %s", policy.ErrInvalidInput, msg) }
	provider := a.Backend
	var sandbox isolated.Profile
	if sandboxID != "" || a.IsIsolated() || existing != nil && existing.IsIsolated() {
		if !strings.HasPrefix(a.ID, "isolated-") || len(a.Args) > 0 || len(a.Env) > 0 || !a.AdminOnly {
			return invalid("隔离代理仅限管理员，ID 需以 isolated- 开头，启动参数由服务器管理")
		}
		if create {
			if sandboxID == "" || a.Command != "" {
				return invalid("请从服务器选择隔离环境")
			}
			a.Backend = "isolated"
			a.Command = "isolated:" + sandboxID
		} else if existing == nil || !existing.IsIsolated() || a.Backend != existing.Backend || a.Command != existing.Command || sandboxID != "" && sandboxID != a.SandboxID() {
			return invalid("不能修改现有代理的隔离环境")
		}
		for _, p := range s.ListIsolatedProfiles() {
			if p.ID == a.SandboxID() {
				sandbox = p
				break
			}
		}
		if sandbox.ID == "" && (create || a.Enabled) {
			return invalid("隔离环境不可用")
		}
		if create && (provider != acp.SandboxProvider(sandbox) || a.ID == sandbox.ID) {
			return invalid("请选择与代理匹配的隔离环境和独立 ID")
		}
		provider = acp.SandboxProvider(sandbox)
	}
	if a.RelayID != "" && !a.AdminOnly {
		return invalid("使用已保存的中转站时仅限管理员")
	}
	if a.RelayID != "" && (create || a.Enabled || existing == nil || existing.RelayID != a.RelayID || existing.Backend != a.Backend) {
		relay, err := acp.SavedRelay(s.control, provider, a.RelayID)
		if err != nil {
			return invalid("中转站不可用或与所选代理不匹配")
		}
		switch provider {
		case "codex":
			if !create || a.IsIsolated() {
				return invalid("请在 Codex 账号设置中切换中转站")
			}
			// Codex owns a writable per-account config. From here on, its existing
			// auth flow handles switching, logout and credential rotation.
			a.RelayID = ""
			return acp.CreateCodexRelayAgent(s.control, s.agentHomesRoot(), a, relay)
		case "claude":
			if a.IsIsolated() {
				if err := sandbox.SelectClaudeHost(strings.TrimPrefix(relay.BaseURL, "https://")); err != nil {
					return invalid(err.Error())
				}
			}
		default:
			return invalid("此代理不支持中转")
		}
	}
	if create {
		return s.control.CreateAgent(a)
	}
	return s.control.UpsertAgent(a)
}
