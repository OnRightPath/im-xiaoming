package transport

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/quota"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Server) HandleQueryAgentMeta(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	if agentID != "" {
		agent, err := s.control.GetAgent(agentID)
		if err != nil || !agent.Enabled || !tc.AllowsAgent(agent.ID) || (agent.AdminOnly && !tc.IsAdmin()) {
			writeErr(w, http.StatusNotFound, "代理不存在或不可访问")
			return
		}
	}
	wsID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	w.Header().Set("Cache-Control", "no-store")
	mode := actor.ProbeCached
	if r.URL.Query().Get("force") == "1" {
		mode = actor.ProbeForce
	} else if r.URL.Query().Get("wait") == "1" {
		mode = actor.ProbeWait
	}
	meta, err := s.actor.ProbeAgent(r.Context(), tc, agentID, wsID, model, threadID, mode)
	if err != nil {
		var requestErr *sdk.RequestError
		if errors.As(err, &requestErr) && requestErr.Code == -32000 {
			writeJSON(w, http.StatusOK, map[string]any{"authRequired": true})
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"meta": meta})
}

func stripInternalEnv(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	var out map[string]string
	for k, v := range src {
		if account.IsInternalEnv(k) {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(src))
		}
		out[k] = v
	}
	return out
}

func (s *Server) isIsolatedAgentHome(ag *store.AgentRecord) bool {
	if s.agentAuth == nil || ag == nil {
		return false
	}
	if s.agentAuth.HasIsolatedHome(ag) {
		return true
	}
	for _, key := range []string{"CODEX_HOME", "HOME"} {
		if p := strings.TrimSpace(ag.Env[key]); p != "" {
			if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
				cp := *ag
				cp.Env = map[string]string{key: real}
				if s.agentAuth.HasIsolatedHome(&cp) {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) resolveQuotaTarget(tc *tenant.Context, rawProvider, agentID string) (provider, resolvedAgentID string, extraEnv map[string]string, ag *store.AgentRecord, statusCode int, errMsg string) {
	if agentID != "" {
		if !tc.AllowsAgent(agentID) {
			return "", "", nil, nil, http.StatusForbidden, "agent access denied"
		}
		if s.control == nil {
			return "", "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
		}
		found, err := s.control.GetAgent(agentID)
		if err != nil || found == nil || !found.Enabled {
			return "", "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
		}
		if found.AdminOnly && !tc.IsAdmin() {
			return "", "", nil, nil, http.StatusForbidden, "admin-only agent"
		}
		if !tc.IsAdmin() && s.isIsolatedAgentHome(found) {
			return "", "", nil, nil, http.StatusForbidden, "admin-only agent"
		}
		if found.IsIsolated() {
			return "", "", nil, nil, http.StatusBadRequest, "unsupported provider"
		}
		agentProvider := quota.InferProvider(found.Backend, found.ID, found.Name, found.Command)
		if d := acp.LookupProvider(found); d != nil && d.ID == "codex" {
			agentProvider = d.ID
		}
		if !quota.SupportedProvider(agentProvider) {
			return "", "", nil, nil, http.StatusBadRequest, "unsupported provider"
		}
		rawNorm := strings.ToLower(strings.TrimSpace(rawProvider))
		if quota.SupportedProvider(rawNorm) && rawNorm != agentProvider {
			return "", "", nil, nil, http.StatusBadRequest, "unsupported provider"
		}
		return agentProvider, found.ID, found.Env, found, 0, ""
	}

	provider = quota.InferProvider(rawProvider, "", "", "")
	if !quota.SupportedProvider(provider) {
		return "", "", nil, nil, http.StatusBadRequest, "unsupported provider"
	}
	if s.control != nil {
		if found, err := s.control.GetAgent(provider); err == nil && found != nil {
			if !tc.AllowsAgent(found.ID) {
				return "", "", nil, nil, http.StatusForbidden, "agent access denied"
			}
			if !found.Enabled {
				return "", "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
			}
			if found.AdminOnly && !tc.IsAdmin() {
				return "", "", nil, nil, http.StatusForbidden, "admin-only agent"
			}
			if !tc.IsAdmin() && s.isIsolatedAgentHome(found) {
				return "", "", nil, nil, http.StatusForbidden, "admin-only agent"
			}
			if found.IsIsolated() {
				return "", "", nil, nil, http.StatusBadRequest, "unsupported provider"
			}
			return provider, found.ID, found.Env, found, 0, ""
		}
	}
	if !tc.IsAdmin() {
		if !tc.AllowsAgent(provider) {
			return "", "", nil, nil, http.StatusForbidden, "agent access denied"
		}
		return "", "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
	}
	return provider, "", nil, nil, 0, ""
}

func codexQuotaAgent(ag *store.AgentRecord) *store.AgentRecord {
	if ag == nil {
		return &store.AgentRecord{ID: "codex", Backend: "codex"}
	}
	if ag.Backend == "codex" {
		return ag
	}
	cp := *ag
	cp.Backend = "codex"
	return &cp
}

func (s *Server) HandleQueryAccountQuota(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.quota == nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	rawProvider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	provider, resolvedAgentID, extraEnv, ag, statusCode, errMsg := s.resolveQuotaTarget(tc, rawProvider, agentID)
	if statusCode != 0 {
		writeErr(w, statusCode, errMsg)
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1"
	var prepareEnv func(context.Context) (map[string]string, error)
	if provider == "codex" {
		if s.agentAuth == nil {
			writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
			return
		}
		resolvedAgentID, prepareEnv = s.agentAuth.CodexQuota(tc, codexQuotaAgent(ag))
	} else {
		sanitized := stripInternalEnv(extraEnv)
		prepareEnv = func(context.Context) (map[string]string, error) {
			return sanitized, nil
		}
	}
	res, err := s.quota.ReadWithEnv(r.Context(), provider, resolvedAgentID, forceRefresh, prepareEnv)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	if tc.IsAdmin() {
		if res.ResetCards != nil {
			res.ResetCards.CanConsume = true
		}
	} else {
		res.ResetCards = nil
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) HandleConsumeAccountQuotaResetCard(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.quota == nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	if s.policy != nil {
		if err := s.policy.AuthorizeAdmin(tc); err != nil {
			if errors.Is(err, tenant.ErrUnauthenticated) {
				writeErr(w, http.StatusUnauthorized, "unauthenticated")
				return
			}
			writeErr(w, http.StatusForbidden, "仅管理员可使用重置卡")
			return
		}
	} else if !tc.IsAdmin() {
		writeErr(w, http.StatusForbidden, "仅管理员可使用重置卡")
		return
	}
	var req struct {
		Provider string `json:"provider"`
		AgentID  string `json:"agentId"`
		CardID   string `json:"cardId"`
	}
	if !decodeJSONBody(w, r, 48<<10, true, &req, "请求体过大", "无效的重置卡请求") {
		return
	}
	agentID := strings.TrimSpace(req.AgentID)
	provider, resolvedAgentID, extraEnv, ag, statusCode, errMsg := s.resolveQuotaTarget(tc, req.Provider, agentID)
	if statusCode != 0 {
		writeErr(w, statusCode, errMsg)
		return
	}
	if !quota.SupportsResetCards(provider) {
		writeErr(w, http.StatusBadRequest, quota.ErrUnsupportedResetCards.Error())
		return
	}
	if provider == "codex" {
		if s.agentAuth == nil {
			writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
			return
		}
		var err error
		extraEnv, err = s.agentAuth.QuotaEnv(r.Context(), tc, codexQuotaAgent(ag))
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
			return
		}
	} else {
		extraEnv = stripInternalEnv(extraEnv)
	}
	res, err := s.quota.ConsumeResetCard(r.Context(), provider, resolvedAgentID, extraEnv, strings.TrimSpace(req.CardID))
	if err != nil {
		code := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, quota.ErrConsumeInProgress):
			code = http.StatusConflict
		case errors.Is(err, quota.ErrUnsupportedResetCards), errors.Is(err, quota.ErrResetCardAuthRequired):
			code = http.StatusBadRequest
		}
		writeErr(w, code, err.Error())
		return
	}
	if res.Quota != nil && res.Quota.ResetCards != nil {
		res.Quota.ResetCards.CanConsume = tc.IsAdmin()
	}
	writeJSON(w, http.StatusOK, res)
}
