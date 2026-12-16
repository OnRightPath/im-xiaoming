package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/kernel/tenant"
)

func (s *Server) SetAgentAuth(service *acp.AgentAuth) {
	if service == nil {
		return
	}
	s.agentAuth = service
	for _, pattern := range []string{
		"GET /api/agent-auth/{id}",
		"POST /api/agent-auth/{id}/start",
		"POST /api/agent-auth/{id}/logout",
		"POST /api/agent-auth/{id}/relay",
		"GET /api/agent-auth/{id}/flows/{flow}",
		"POST /api/agent-auth/{id}/flows/{flow}/respond",
		"POST /api/agent-auth/{id}/flows/{flow}/cancel",
	} {
		s.mux.HandleFunc(pattern, s.auth.RequireAuth(s.handleAgentAuth))
	}
}

func (s *Server) handleAgentAuth(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	ag, err := s.control.GetAgent(r.PathValue("id"))
	if err != nil || (!ag.Enabled && !tc.IsAdmin()) || !tc.AllowsAgent(ag.ID) || (ag.AdminOnly && !tc.IsAdmin()) {
		writeErr(w, http.StatusNotFound, "代理不存在或不可访问")
		return
	}
	var out any
	id := r.PathValue("flow")
	switch r.Pattern {
	case "GET /api/agent-auth/{id}":
		out = s.agentAuth.Status(r.Context(), tc, ag)
	case "POST /api/agent-auth/{id}/start":
		var input struct {
			Method string `json:"methodId"`
		}
		if !decodeAuthInput(w, r, &input) {
			return
		}
		out, err = s.agentAuth.Start(tc, ag, input.Method)
	case "POST /api/agent-auth/{id}/logout":
		out, err = s.agentAuth.Logout(tc, ag)
	case "POST /api/agent-auth/{id}/relay":
		var input acp.RelayApplyRequest
		if !decodeAuthInput(w, r, &input) {
			return
		}
		out, err = s.agentAuth.ApplyRelay(r.Context(), tc, ag, input)
	case "GET /api/agent-auth/{id}/flows/{flow}":
		out, err = s.agentAuth.ReadFlow(tc, ag, id)
	case "POST /api/agent-auth/{id}/flows/{flow}/respond":
		var input acp.AuthResponse
		if !decodeAuthInput(w, r, &input) {
			return
		}
		err = s.agentAuth.Respond(tc, ag, id, input)
	case "POST /api/agent-auth/{id}/flows/{flow}/cancel":
		err = s.agentAuth.Cancel(tc, ag, id)
	}
	if err != nil {
		switch {
		case errors.Is(err, acp.ErrAuthFlow):
			writeErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, acp.ErrAuthBusy):
			writeErr(w, http.StatusConflict, err.Error())
		case errors.Is(err, acp.ErrAuthUnsupported):
			writeErr(w, http.StatusForbidden, err.Error())
		case errors.Is(err, acp.ErrAuthInput), errors.Is(err, acp.ErrRelayInvalid):
			writeErr(w, http.StatusBadRequest, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, "代理凭据操作失败，请稍后重试")
		}
		return
	}
	if out == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func decodeAuthInput(w http.ResponseWriter, r *http.Request, value any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 48<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return false
		}
		writeErr(w, http.StatusBadRequest, "无效的登录请求")
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		writeErr(w, http.StatusBadRequest, "无效的登录请求")
		return false
	}
	return true
}
