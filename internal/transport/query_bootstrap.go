package transport

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Server) HandleQueryBootstrap(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	_, _ = s.workbench.AutoArchiveStaleThreadsForUser(tc.UserID, time.Now().UTC())
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	boot := st.Bootstrap()
	agents, _ := s.control.ListAgents()
	userDefaults, _ := s.control.ListUserAgentDefaults(tc.UserID)
	filtered := make([]any, 0, len(agents))
	for _, a := range agents {
		if a.Enabled && tc.AllowsAgent(a.ID) && (!a.AdminOnly || tc.IsAdmin()) {
			v := a.ToPublic()
			v.DefaultModel, v.DefaultEffort = store.ResolveAgentDefaults(a, userDefaults[a.ID])
			if v.DefaultModel != "" && !tc.AllowsModel(v.DefaultModel) {
				v.DefaultModel = ""
			}
			if s.agentAuth != nil {
				v.AuthState, v.AuthDetail, v.CanManageAuth = s.agentAuth.QuickState(tc, a)
			}
			filtered = append(filtered, v)
		}
	}
	defaultProjectRoot := tc.WorkspaceRoot
	if tc.IsAdmin() {
		if cand := strings.TrimSpace(s.cfg.AdminProjectsDir); cand != "" {
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				defaultProjectRoot = cand
			}
		}
	}
	sandboxStatus := s.sandbox.Status()
	sandboxStatus["posture"] = s.sandbox.Posture(tc)
	sandboxStatus["nativeBroker"] = s.workbench.NativeAvailable()
	writeJSON(w, http.StatusOK, map[string]any{
		"bootstrap": boot,
		"agents":    filtered,
		"kernel": map[string]any{
			"version":               s.cfg.Version,
			"architecture":          "Event-Sourced Actor & Snapshot Workspace Kernel",
			"tenantUserId":          tc.UserID,
			"workspaceRoot":         tc.WorkspaceRoot,
			"defaultProjectRoot":    defaultProjectRoot,
			"latestSeq":             boot.Seq,
			"sandbox":               sandboxStatus,
			"threadAutoArchiveDays": s.workbench.ThreadAutoArchiveDays(),
		},
	})
}

func (s *Server) HandleQueryThread(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	th, ok := st.GetThread(id)
	if !ok || th.ScheduledJobID != "" {
		writeErr(w, http.StatusNotFound, "thread not found")
		return
	}
	q := r.URL.Query()
	opts := projection.TimelineOptions{Slim: q.Get("full") != "1"}
	paged := opts.Slim && (q.Has("limit") || q.Has("before"))
	if paged {
		opts.Limit = 80
		if q.Has("limit") {
			opts.Limit, err = strconv.Atoi(q.Get("limit"))
			if err != nil || opts.Limit < 1 || opts.Limit > 200 {
				writeErr(w, http.StatusBadRequest, "invalid page size")
				return
			}
		}
		if q.Has("before") {
			opts.Before, err = strconv.ParseUint(q.Get("before"), 10, 63)
			if err != nil || opts.Before == 0 {
				writeErr(w, http.StatusBadRequest, "invalid history cursor")
				return
			}
		}
	}
	page, err := st.ReadTimeline(r.Context(), id, opts)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "thread history unavailable")
		return
	}
	resp := map[string]any{"seq": page.Seq, "thread": th, "turns": page.Turns}
	if paged {
		resp["hasMore"] = page.HasMore
		if page.HasMore {
			resp["before"] = strconv.FormatUint(page.Before, 10)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) HandleQueryThreadTool(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	turnID := strings.TrimSpace(r.URL.Query().Get("turnId"))
	toolCallID := strings.TrimSpace(r.URL.Query().Get("toolCallId"))
	if toolCallID == "" || (threadID == "" && turnID == "") {
		writeErr(w, http.StatusBadRequest, "threadId/turnId and toolCallId required")
		return
	}
	if s.proj != nil {
		state, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		if threadID == "" {
			threadID, _, _, _ = state.TurnIdentity(turnID)
		}
		if thread, ok := state.GetThread(threadID); !ok || thread.ScheduledJobID != "" {
			writeErr(w, http.StatusNotFound, "tool call not found")
			return
		}
	}
	payloads, err := s.journal.ToolEvents(tc.UserID, threadID, turnID, toolCallID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tv, ok := projection.MergeToolDetails(payloads, toolCallID)
	if !ok {
		writeErr(w, http.StatusNotFound, "tool call not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tool": tv})
}

func (s *Server) HandleQueryThreadThinking(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	turnID := strings.TrimSpace(r.URL.Query().Get("turnId"))
	if turnID == "" {
		writeErr(w, http.StatusBadRequest, "turnId required")
		return
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	resolvedThreadID := threadID
	if resolvedThreadID == "" {
		resolvedThreadID, _, _, _ = st.TurnIdentity(turnID)
	}
	if th, ok := st.GetThread(resolvedThreadID); !ok || th.ScheduledJobID != "" {
		writeErr(w, http.StatusNotFound, "turn not found")
		return
	}
	thinking, thoughtBlocks, ok, err := st.ReadThinking(r.Context(), resolvedThreadID, turnID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "thinking detail unavailable")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "turn not found")
		return
	}
	resp := map[string]any{"turnId": turnID, "thinking": thinking}
	if len(thoughtBlocks) > 0 {
		resp["thoughtBlocks"] = thoughtBlocks
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) HandleQueryEvents(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	afterSeq, _ := strconv.ParseUint(r.URL.Query().Get("afterSeq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	evs, err := s.journal.Replay(tc.UserID, afterSeq, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range evs {
		evs[i] = publicEvent(evs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs})
}
