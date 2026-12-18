package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const maxCommandBodyBytes = 4 * 1024 * 1024 // 4MB cap on command payloads

type commandEnvelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// HandleCommand is the thin HTTP adapter over workbench.Service (the typed write bus).
func (s *Server) HandleCommand(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCommandBodyBytes)
	var env commandEnvelope
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&env); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "command payload too large")
			return
		}
		writeErr(w, http.StatusBadRequest, "invalid command payload")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "invalid command payload")
		return
	}

	result, err := s.workbench.Dispatch(r.Context(), tc, env.Type, env.Payload)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	if id, ok := result["id"].(int64); env.Type == "admin.user.delete" && ok {
		s.closeUserStreams(id)
	}
	writeJSON(w, http.StatusOK, result)
}

func writeDomainErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tenant.ErrUnauthenticated):
		writeErr(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, tenant.ErrForbidden),
		errors.Is(err, tenant.ErrPathEscape),
		errors.Is(err, policy.ErrAgentDenied),
		errors.Is(err, policy.ErrModelDenied),
		errors.Is(err, sandbox.ErrSandboxUnavailable):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, policy.ErrQuotaExceeded):
		writeErr(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, store.ErrAgendaOwned):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, agenda.ErrConflict), errors.Is(err, journal.ErrSequenceChanged):
		writeErr(w, http.StatusConflict, agenda.ErrConflict.Error())
	case errors.Is(err, projectbroker.ErrConflict), errors.Is(err, tenant.ErrFileChanged):
		writeErr(w, http.StatusConflict, "项目已变化，未覆盖本地修改。请刷新并检查冲突。")
	case errors.Is(err, policy.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, policy.ErrInvalidInput):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}
