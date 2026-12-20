package workbench

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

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

func (s *Service) adminUserCreate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		Username      string   `json:"username"`
		DisplayName   string   `json:"displayName"`
		Password      string   `json:"password"`
		Role          string   `json:"role"`
		AllowedAgents []string `json:"allowedAgents"`
		AllowedModels []string `json:"allowedModels"`
		QuotaLimit2h  float64  `json:"quotaLimit2h"`
		QuotaLimitDay float64  `json:"quotaLimitDay"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	username, err := validateIdent(p.Username)
	if err != nil || len(p.Password) < 6 {
		return nil, fmt.Errorf("%w: 用户名仅限字母数字._-且密码至少 6 位", policy.ErrInvalidInput)
	}
	if p.Role == "" {
		p.Role = tenant.RoleUser
	}
	if p.Role != tenant.RoleUser && p.Role != tenant.RoleAdmin {
		return nil, fmt.Errorf("%w: invalid role", policy.ErrInvalidInput)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(p.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	u := &store.UserRecord{
		Username:       username,
		PasswordHash:   string(hash),
		DisplayName:    strings.TrimSpace(p.DisplayName),
		Role:           p.Role,
		WorkspaceRoot:  filepath.Join(s.cfg.WorkspaceBaseDir, username),
		SkillsRoot:     filepath.Join(s.cfg.DataDir, "skills", username),
		AllowedAgents:  p.AllowedAgents,
		AllowedModels:  p.AllowedModels,
		QuotaLimit2h:   p.QuotaLimit2h,
		QuotaLimitDay:  p.QuotaLimitDay,
		PrivacyEnabled: true,
	}
	if u.DisplayName == "" {
		u.DisplayName = u.Username
	}
	if err := s.control.CreateUser(u); err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	_ = os.MkdirAll(u.WorkspaceRoot, 0o755)
	_ = os.MkdirAll(u.SkillsRoot, 0o755)
	return map[string]any{"user": u}, nil
}

func (s *Service) adminUserDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID int64 `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || p.ID <= 0 {
		return nil, fmt.Errorf("%w: invalid user id", policy.ErrInvalidInput)
	}
	if p.ID == tc.UserID {
		return nil, fmt.Errorf("%w: 不能删除自己的账号", tenant.ErrForbidden)
	}
	target, err := s.control.GetUserByID(p.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, policy.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if target.Role != tenant.RoleUser {
		return nil, fmt.Errorf("%w: 只能删除普通成员", tenant.ErrForbidden)
	}
	if err := s.control.DeleteMember(p.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, policy.ErrNotFound
		}
		return nil, err
	}
	return map[string]any{"ok": true, "id": p.ID}, nil
}

func (s *Service) adminUserUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID            int64     `json:"id"`
		DisplayName   *string   `json:"displayName"`
		Password      *string   `json:"password"`
		Role          *string   `json:"role"`
		Disabled      *bool     `json:"disabled"`
		AllowedAgents *[]string `json:"allowedAgents"`
		AllowedModels *[]string `json:"allowedModels"`
		QuotaLimit2h  *float64  `json:"quotaLimit2h"`
		QuotaLimitDay *float64  `json:"quotaLimitDay"`
	}
	if err := decodePayload(raw, &p); err != nil || p.ID <= 0 {
		return nil, fmt.Errorf("%w: invalid user payload", policy.ErrInvalidInput)
	}
	var patch store.UserPatch
	if p.Password != nil {
		pw := *p.Password
		if len(pw) < 6 {
			return nil, fmt.Errorf("%w: 密码至少 6 位", policy.ErrInvalidInput)
		}
		if len([]byte(pw)) > 72 {
			return nil, fmt.Errorf("%w: 密码长度不能超过 72 字节", policy.ErrInvalidInput)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		h := string(hash)
		patch.PasswordHash = &h
	}
	if p.DisplayName != nil {
		dn := strings.TrimSpace(*p.DisplayName)
		patch.DisplayName = &dn
	}
	if p.Role != nil {
		if *p.Role != tenant.RoleUser && *p.Role != tenant.RoleAdmin {
			return nil, fmt.Errorf("%w: invalid role", policy.ErrInvalidInput)
		}
		role := *p.Role
		patch.Role = &role
	}
	if p.Disabled != nil {
		disabled := *p.Disabled
		patch.Disabled = &disabled
	}
	if p.QuotaLimit2h != nil {
		q := *p.QuotaLimit2h
		patch.QuotaLimit2h = &q
	}
	if p.QuotaLimitDay != nil {
		q := *p.QuotaLimitDay
		patch.QuotaLimitDay = &q
	}
	if p.AllowedAgents != nil {
		ag := append([]string(nil), (*p.AllowedAgents)...)
		patch.AllowedAgents = &ag
	}
	if p.AllowedModels != nil {
		md := append([]string(nil), (*p.AllowedModels)...)
		patch.AllowedModels = &md
	}
	if p.ID != tc.UserID && (patch.PasswordHash != nil || (patch.Disabled != nil && *patch.Disabled)) {
		patch.RevokeTokens = true
	}

	updated, err := s.control.PatchUser(p.ID, patch)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: user not found", policy.ErrNotFound)
		}
		return nil, err
	}
	return map[string]any{"user": updated}, nil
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

func (s *Service) adminRelayUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		BaseURL  string `json:"baseUrl"`
		APIKey   string `json:"apiKey"`
		Provider string `json:"provider"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	normURL, err := acp.NormalizeProviderRelay(strings.TrimSpace(p.Provider), p.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", policy.ErrInvalidInput, err.Error())
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		id = "relay-" + uuid.NewString()[:8]
	} else {
		validID, err := validateIdent(id)
		if err != nil {
			return nil, err
		}
		id = validID
	}
	key := strings.TrimSpace(p.APIKey)
	if key == "" {
		existing, err := s.control.GetRelayProfile(id)
		if err != nil || strings.TrimSpace(existing.APIKey) == "" {
			return nil, fmt.Errorf("%w: API 密钥不能为空", policy.ErrInvalidInput)
		}
	} else if len(key) > 4096 || strings.ContainsAny(key, "\x00\r\n") {
		return nil, fmt.Errorf("%w: API 密钥格式无效", policy.ErrInvalidInput)
	}
	rec := &store.RelayProfile{
		ID:       id,
		Name:     strings.TrimSpace(p.Name),
		BaseURL:  normURL,
		APIKey:   key,
		Provider: strings.TrimSpace(p.Provider),
	}
	if err := s.control.UpsertRelayProfile(rec); err != nil {
		return nil, err
	}
	if rec.Provider == "claude" && p.ID != "" && key != "" {
		agents, err := s.control.ListAgents()
		if err != nil {
			return nil, err
		}
		for _, ag := range agents {
			if ag.RelayID == rec.ID {
				s.evictAgentRuntime(ag.ID, true)
			}
		}
	}
	return map[string]any{"ok": true, "relay": rec.ToView(), "relays": s.ListRelayViews()}, nil
}

func (s *Service) adminRelayDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: relay id required", policy.ErrInvalidInput)
	}
	if err := s.control.DeleteRelayProfile(p.ID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "relays": s.ListRelayViews()}, nil
}

func (s *Service) ListRelayViews() []store.RelayView {
	list, err := s.control.ListRelayProfiles()
	if err != nil || len(list) == 0 {
		return []store.RelayView{}
	}
	out := make([]store.RelayView, 0, len(list))
	for _, item := range list {
		out = append(out, item.ToView())
	}
	return out
}

func (s *Service) adminPricingUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p store.PricingRecord
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ModelPattern) == "" {
		return nil, fmt.Errorf("%w: modelPattern required", policy.ErrInvalidInput)
	}
	if err := s.control.UpsertPricing(&p); err != nil {
		return nil, err
	}
	return map[string]any{"pricing": p}, nil
}

func (s *Service) adminPricingDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ModelPattern string `json:"modelPattern"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ModelPattern) == "" {
		return nil, fmt.Errorf("%w: modelPattern required", policy.ErrInvalidInput)
	}
	if err := s.control.DeletePricing(p.ModelPattern); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *Service) adminPricingSync(ctx context.Context, tc *tenant.Context) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	if s.pricing == nil {
		return nil, fmt.Errorf("pricing syncer unavailable")
	}
	st, syncErr := s.pricing.SyncNow(ctx)
	res := map[string]any{"status": st}
	if syncErr != nil {
		res["warning"] = syncErr.Error()
	}
	return res, nil
}

func (s *Service) userPrivacySet(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodePayload(raw, &p); err != nil || p.Enabled == nil {
		return nil, fmt.Errorf("%w: enabled boolean required", policy.ErrInvalidInput)
	}
	if s.privacy == nil || !s.privacy.Enabled() {
		return nil, fmt.Errorf("%w: 服务端未启用隐私保护引擎", policy.ErrInvalidInput)
	}
	enabled := *p.Enabled
	if err := s.control.SetUserPrivacyEnabled(tc.UserID, enabled); err != nil {
		return nil, err
	}
	s.privacy.SetUserEnabled(tc.UserID, enabled)
	evicted := 0
	if s.actor != nil {
		evicted = s.actor.RefreshUserPrivacy(tc.UserID)
	}
	return map[string]any{
		"ok":                 true,
		"privacyEnabled":     enabled,
		"evictedConnections": evicted,
		"privacy":            s.privacy.StatusForUser(ctx, tc.UserID),
	}, nil
}

func (s *Service) userAgentDefaultsSet(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		AgentID       string  `json:"agentId"`
		DefaultModel  *string `json:"defaultModel"`
		DefaultEffort *string `json:"defaultEffort"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	agentID := strings.TrimSpace(p.AgentID)
	if agentID == "" {
		return nil, fmt.Errorf("%w: agentId required", policy.ErrInvalidInput)
	}
	if p.DefaultModel == nil && p.DefaultEffort == nil {
		return nil, fmt.Errorf("%w: defaultModel or defaultEffort required", policy.ErrInvalidInput)
	}
	if !tc.AllowsAgent(agentID) {
		return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, agentID)
	}
	ag, err := s.control.GetAgent(agentID)
	if err != nil || !ag.Enabled || (ag.AdminOnly && !tc.IsAdmin()) {
		return nil, fmt.Errorf("%w: agent not found", policy.ErrNotFound)
	}
	var modelPtr, effortPtr *string
	if p.DefaultModel != nil {
		m := strings.TrimSpace(*p.DefaultModel)
		if len(m) > 256 {
			return nil, fmt.Errorf("%w: defaultModel too long", policy.ErrInvalidInput)
		}
		if m != "" && !tc.AllowsModel(m) {
			return nil, fmt.Errorf("%w: %s", policy.ErrModelDenied, m)
		}
		modelPtr = &m
	}
	if p.DefaultEffort != nil {
		e := strings.TrimSpace(*p.DefaultEffort)
		if len(e) > 64 {
			return nil, fmt.Errorf("%w: defaultEffort too long", policy.ErrInvalidInput)
		}
		effortPtr = &e
	}
	pref, err := s.control.SetUserAgentDefault(tc.UserID, ag.ID, modelPtr, effortPtr)
	if err != nil {
		return nil, err
	}
	effModel, effEffort := store.ResolveAgentDefaults(ag, pref)
	if effModel != "" && !tc.AllowsModel(effModel) {
		effModel = ""
	}
	return map[string]any{
		"ok":            true,
		"agentId":       ag.ID,
		"defaultModel":  effModel,
		"defaultEffort": effEffort,
	}, nil
}
