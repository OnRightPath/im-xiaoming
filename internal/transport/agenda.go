package transport

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Server) HandleQueryAgenda(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	query := r.URL.Query()
	from, err := time.Parse(time.RFC3339, query.Get("from"))
	until, endErr := time.Parse(time.RFC3339, query.Get("until"))
	if err != nil || endErr != nil || !until.After(from) || until.Sub(from) > 366*24*time.Hour {
		writeErr(w, http.StatusBadRequest, "invalid calendar window")
		return
	}
	projection, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	state, seq := projection.AgendaSnapshot()
	entries := []agenda.Entry{}
	for _, item := range state.Items {
		if !item.Deleted && item.Schedule.Slot.Primary() != "" {
			entries = append(entries, item.Window(from, until)...)
		}
	}
	transfers, err := s.control.AgendaTransfers(tc.UserID)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response := map[string]any{"seq": seq, "entries": entries, "transfers": transfers}
	if query.Get("snapshot") == "1" {
		response["agenda"] = state.Snapshot(false)
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) HandleAgendaHistory(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	query := r.URL.Query()
	before, _ := strconv.ParseUint(query.Get("before"), 10, 63)
	runs, cursor, err := s.journal.AgendaHistory(tc.UserID, query.Get("id"), before)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	item := st.AgendaItem(query.Get("id"))
	retryable := map[string]bool{}
	for i := range runs {
		run := &runs[i]
		if !item.CurrentRun(run) || (run.Status != "failed" && run.Status != "cancelled") {
			continue
		}
		source, err := s.journal.AgendaRetrySource(tc.UserID, item.ID, run.ID)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		retryable[run.ID] = source != nil && source.Status == run.Status
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "before": cursor, "retryable": retryable})
}

func (s *Server) HandleAgendaResult(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	body, err := s.journal.AgendaResult(tc.UserID, r.URL.Query().Get("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, sql.ErrNoRows) || errors.Is(err, policy.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "result unavailable")
			return
		}
		writeDomainErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"body": body})
}
