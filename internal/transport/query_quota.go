package transport

import (
	"errors"
	"net/http"
	"strings"

	sdk "github.com/coder/acp-go-sdk"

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

func (s *Server) resolveQuotaTarget(tc *tenant.Context, rawProvider, agentID string, requireAgentRecord bool) (string, map[string]string, *store.AgentRecord, int, string) {
	var (
		ag        *store.AgentRecord
		extraEnv  map[string]string
		agName    string
		agCmd     string
		agBackend string
	)
	if agentID != "" {
		if !tc.AllowsAgent(agentID) {
			return "", nil, nil, http.StatusForbidden, "agent access denied"
		}
		found, err := s.control.GetAgent(agentID)
		if err == nil && found != nil {
			if !found.Enabled {
				return "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
			}
			if found.AdminOnly && !tc.IsAdmin() {
				return "", nil, nil, http.StatusForbidden, "admin-only agent"
			}
			ag = found
			extraEnv = found.Env
			agName = found.Name
			agCmd = found.Command
			agBackend = found.Backend
		} else if requireAgentRecord {
			return "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
		}
	}
	provider := quota.InferProvider(rawProvider, agentID, agName, agCmd)
	if !quota.SupportedProvider(provider) && agBackend != "" {
		provider = quota.InferProvider(agBackend, agentID, agName, agCmd)
	}
	if !quota.SupportedProvider(provider) {
		return "", nil, nil, http.StatusBadRequest, "unsupported provider"
	}
	return provider, extraEnv, ag, 0, ""
}

func (s *Server) HandleQueryAccountQuota(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.quota == nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	rawProvider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	provider, extraEnv, _, statusCode, errMsg := s.resolveQuotaTarget(tc, rawProvider, agentID, false)
	if statusCode != 0 {
		writeErr(w, statusCode, errMsg)
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1"
	res, err := s.quota.Read(r.Context(), provider, agentID, extraEnv, forceRefresh)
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
	provider, extraEnv, _, statusCode, errMsg := s.resolveQuotaTarget(tc, req.Provider, agentID, agentID != "")
	if statusCode != 0 {
		writeErr(w, statusCode, errMsg)
		return
	}
	if !quota.SupportsResetCards(provider) {
		writeErr(w, http.StatusBadRequest, quota.ErrUnsupportedResetCards.Error())
		return
	}
	res, err := s.quota.ConsumeResetCard(r.Context(), provider, agentID, extraEnv, strings.TrimSpace(req.CardID))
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
