package transport

import (
	"database/sql"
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

// decodeJSONBody decodes a single bounded JSON value from r.Body into dst,
// rejecting oversized payloads with 413 and malformed/trailing JSON with 400.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, disallowUnknown bool, dst any, tooLargeMsg, invalidMsg string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, tooLargeMsg)
			return false
		}
		writeErr(w, http.StatusBadRequest, invalidMsg)
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, tooLargeMsg)
			return false
		}
		writeErr(w, http.StatusBadRequest, invalidMsg)
		return false
	}
	return true
}

func classifyDomainErr(err error) (int, string) {
	switch {
	case errors.Is(err, tenant.ErrUnauthenticated):
		return http.StatusUnauthorized, err.Error()
	case errors.Is(err, tenant.ErrForbidden),
		errors.Is(err, tenant.ErrPathEscape),
		errors.Is(err, policy.ErrAgentDenied),
		errors.Is(err, policy.ErrModelDenied),
		errors.Is(err, sandbox.ErrSandboxUnavailable):
		return http.StatusForbidden, err.Error()
	case errors.Is(err, policy.ErrQuotaExceeded), errors.Is(err, policy.ErrRateLimited):
		return http.StatusTooManyRequests, err.Error()
	case errors.Is(err, store.ErrAgendaOwned):
		return http.StatusConflict, err.Error()
	case errors.Is(err, journal.ErrSequenceChanged):
		return http.StatusConflict, "内容已更新，请核对后再保存"
	case errors.Is(err, agenda.ErrConflict):
		return http.StatusConflict, agenda.ErrConflict.Error()
	case errors.Is(err, projectbroker.ErrConflict), errors.Is(err, tenant.ErrFileChanged):
		return http.StatusConflict, "项目已变化，未覆盖本地修改。请刷新并检查冲突。"
	case errors.Is(err, policy.ErrNotFound), errors.Is(err, store.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, policy.ErrInvalidInput):
		return http.StatusBadRequest, err.Error()
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func writeDomainErr(w http.ResponseWriter, err error) {
	status, msg := classifyDomainErr(err)
	writeErr(w, status, msg)
}
