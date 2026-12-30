package transport

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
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
	familyMembers, contactRequests, ownShares, shared := s.buildSharedBundle(tc, &boot)
	writeJSON(w, http.StatusOK, map[string]any{
		"bootstrap":       boot,
		"agents":          filtered,
		"familyMembers":   familyMembers,
		"contactRequests": contactRequests,
		"ownShares":       ownShares,
		"shared":          shared,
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
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	th, exists := st.GetThread(id)
	if !exists || th.ScheduledJobID != "" {
		writeErr(w, http.StatusNotFound, "thread not found")
		return
	}
	crossTenant := ownerUserID != tc.UserID
	var sharePerm, shareSource string
	if crossTenant {
		var allowed bool
		sharePerm, shareSource, allowed = s.authorizeCrossTenantThread(ownerUserID, tc, st, th)
		if !allowed {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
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
	var threadPayload any = th
	turns := page.Turns
	if crossTenant {
		turns = filterSharedTurns(page.Turns)
		ownerRec, _ := s.control.GetUserByID(ownerUserID)
		if ownerRec == nil {
			ownerRec = &store.UserRecord{ID: ownerUserID}
		}
		wsName := ""
		if ws, ok := st.GetWorkspace(th.WorkspaceID); ok {
			wsName = ws.Name
		}
		usersMap := map[int64]*store.UserRecord{}
		if list, err := s.control.ListActiveUsers(); err == nil {
			for _, u := range list {
				usersMap[u.ID] = u
			}
		}
		participants := s.threadParticipants(ownerUserID, th, usersMap)
		var sum *share.SummaryView
		if sr, err := s.control.GetShareSummary(ownerUserID, store.ShareTargetThread, th.ID); err == nil {
			sum = share.SummaryViewFromRecord(sr)
		}
		threadPayload = share.ThreadPayload(th, ownerRec, wsName, sharePerm, shareSource, participants, sum)
	}
	resp := map[string]any{"seq": page.Seq, "thread": threadPayload, "turns": turns}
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
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	if ownerUserID != tc.UserID && s.proj == nil {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if s.proj != nil {
		state, err := s.proj.StateFor(ownerUserID)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		if threadID == "" {
			threadID, _, _, _ = state.TurnIdentity(turnID)
		}
		thread, exists := state.GetThread(threadID)
		if !exists || thread.ScheduledJobID != "" {
			writeErr(w, http.StatusNotFound, "tool call not found")
			return
		}
		if ownerUserID != tc.UserID {
			if _, _, allowed := s.authorizeCrossTenantThread(ownerUserID, tc, state, thread); !allowed {
				writeErr(w, http.StatusForbidden, "forbidden")
				return
			}
			// Do not read raw journal tool events on behalf of other tenants.
			for round, targets := range projection.DialogueRounds(state.ThreadSnapshot(threadID).Turns) {
				if !targets.Native() {
					continue
				}
				for _, turn := range round {
					if turn == nil || (turnID != "" && turn.ID != turnID) {
						continue
					}
					for _, tool := range turn.Tools {
						if tool.ToolCallID == toolCallID {
							writeJSON(w, http.StatusOK, map[string]any{"tool": share.ToolSummary(tool)})
							return
						}
					}
				}
			}
			writeErr(w, http.StatusNotFound, "tool call not found")
			return
		}
	}
	payloads, err := s.journal.ToolEvents(ownerUserID, threadID, turnID, toolCallID)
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
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	if ownerUserID != tc.UserID {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	resolvedThreadID := threadID
	if resolvedThreadID == "" {
		resolvedThreadID, _, _, _ = st.TurnIdentity(turnID)
	}
	th, exists := st.GetThread(resolvedThreadID)
	if !exists || th.ScheduledJobID != "" {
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
