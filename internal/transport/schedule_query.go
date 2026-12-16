package transport

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Server) SetScheduler(sched *scheduler.Service) {
	s.scheduler = sched
}

func (s *Server) HandleQuerySchedules(w http.ResponseWriter, _ *http.Request, tc *tenant.Context) {
	if s.scheduler == nil {
		writeErr(w, http.StatusServiceUnavailable, "scheduler unavailable")
		return
	}
	jobs, err := s.scheduler.ListJobs(tc)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	recentRuns, err := s.scheduler.ListRuns(tc, "", 30)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	activeJobIDs := s.scheduler.ActiveJobIDs(tc.UserID)
	if activeJobIDs == nil {
		activeJobIDs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs":         jobs,
		"recentRuns":   recentRuns,
		"activeJobIds": activeJobIDs,
	})
}

func (s *Server) HandleQueryScheduleRuns(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.scheduler == nil {
		writeErr(w, http.StatusServiceUnavailable, "scheduler unavailable")
		return
	}
	jobID := strings.TrimSpace(r.URL.Query().Get("jobId"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	runs, err := s.scheduler.ListRuns(tc, jobID, limit)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) HandleQuerySchedulePreview(w http.ResponseWriter, r *http.Request, _ *tenant.Context) {
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("scheduleKind"))
	if kind == "" {
		kind = store.ScheduleKindCron
	}
	cronExpr := strings.TrimSpace(q.Get("cronExpr"))
	intervalSec, _ := strconv.Atoi(strings.TrimSpace(q.Get("intervalSec")))
	tz := strings.TrimSpace(q.Get("timezone"))
	var runAt *time.Time
	if raw := strings.TrimSpace(q.Get("runAt")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid runAt RFC3339 timestamp")
			return
		}
		u := parsed.UTC()
		runAt = &u
	}
	nextRuns, err := scheduler.PreviewNextRuns(kind, cronExpr, intervalSec, runAt, tz, time.Now().UTC(), 3)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	formatted := make([]string, 0, len(nextRuns))
	for _, ts := range nextRuns {
		formatted = append(formatted, ts.UTC().Format(time.RFC3339))
	}
	writeJSON(w, http.StatusOK, map[string]any{"nextRuns": formatted})
}
