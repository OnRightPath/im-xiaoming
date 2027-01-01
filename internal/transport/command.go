package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"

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

// HandleSaveText bounds the actual UTF-8 file, independent of JSON escaping.
// Scope, version, path and journal checks stay on the typed command bus.
func (s *Server) HandleSaveText(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if r.Header.Get("Content-Type") != "application/octet-stream" {
		writeErr(w, http.StatusUnsupportedMediaType, "expected UTF-8 file bytes")
		return
	}
	owner, ok := parseOwnerUserIDQuery(r, tc)
	q := r.URL.Query()
	if !ok || q.Get("version") == "" || q.Get("workspaceId") == "" || q.Get("path") == "" {
		writeErr(w, http.StatusBadRequest, "missing or invalid file metadata")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTextFilePreviewBytes))
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			writeErr(w, http.StatusRequestEntityTooLarge, "文本文件不能超过 16 MiB")
		} else {
			writeErr(w, http.StatusBadRequest, "invalid file body")
		}
		return
	}
	if !utf8.Valid(body) {
		writeErr(w, http.StatusBadRequest, "expected UTF-8 text")
		return
	}
	payload, err := json.Marshal(map[string]any{"ownerUserId": owner, "workspaceId": q.Get("workspaceId"), "path": q.Get("path"), "version": q.Get("version"), "content": string(body)})
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	result, err := s.workbench.Dispatch(r.Context(), tc, "workspace.file.write", payload)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
