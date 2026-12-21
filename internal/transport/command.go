package transport

import (
	"encoding/json"
	"net/http"

	"im-xiaoming/internal/kernel/tenant"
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
	var env commandEnvelope
	if !decodeJSONBody(w, r, maxCommandBodyBytes, false, &env, "command payload too large", "invalid command payload") {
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
