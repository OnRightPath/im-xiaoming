package transport

import (
	"net/http"
	"strconv"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/tenant"
)

func (s *Server) HandleQueryAgenda(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	query := r.URL.Query()
	from, err := time.Parse(time.RFC3339, query.Get("from"))
	until, endErr := time.Parse(time.RFC3339, query.Get("until"))
	if err != nil || endErr != nil || !until.After(from) || until.Sub(from) > 366*24*time.Hour {
		writeErr(w, 400, "invalid calendar window")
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
	writeJSON(w, 200, response)
}

func (s *Server) HandleAgendaHistory(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	query := r.URL.Query()
	before, _ := strconv.ParseUint(query.Get("before"), 10, 63)
	runs, cursor, err := s.journal.AgendaHistory(tc.UserID, query.Get("id"), before)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"runs": runs, "before": cursor})
}

func (s *Server) HandleAgendaResult(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	body, err := s.journal.AgendaResult(tc.UserID, r.URL.Query().Get("id"))
	if err != nil {
		writeErr(w, 404, "result unavailable")
		return
	}
	writeJSON(w, 200, map[string]string{"body": body})
}
