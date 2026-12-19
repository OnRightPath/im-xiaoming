package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type execOutcome struct {
	status       string // succeeded | failed | cancelled
	threadID     string
	exitCode     *int
	bodyMarkdown string
	summary      string
	errText      string
}

func (s *Service) executeAgentTurn(
	ctx context.Context,
	tc *tenant.Context,
	job *store.ScheduledJobRecord,
	runID string,
	startedAt time.Time,
) execOutcome {
	var payload store.AgentTurnPayload
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: fmt.Sprintf("invalid agent payload: %v", err)}
	}
	prompt := strings.TrimSpace(payload.Prompt)
	if prompt == "" {
		return execOutcome{status: store.RunStatusFailed, errText: "agent prompt is empty"}
	}

	wsID, err := s.resolveWorkspaceID(tc, job.WorkspaceID)
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	}

	agentID, modelName, effort, err := s.resolveAgentConfig(tc, payload.AgentID, payload.Model, payload.ThinkingEffort)
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	}
	if err := s.policy.AuthorizeTurn(tc, agentID, modelName); err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	}

	loc, _, _ := LoadTimezone(job.Timezone)
	if loc == nil {
		loc = time.UTC
	}

	sessionMode := strings.ToLower(strings.TrimSpace(payload.SessionMode))
	if sessionMode == "" {
		sessionMode = store.SessionModeNewThread
	}

	priorThread := payload.ThreadID
	threadID, err := s.ensureScheduledThread(tc, job, &payload, wsID, agentID, modelName, effort, sessionMode, startedAt.In(loc))
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	}
	if sessionMode == store.SessionModeReuse && priorThread != threadID {
		if updatedRaw, err := json.Marshal(payload); err == nil {
			_ = s.control.UpdateScheduledJobPayload(tc.UserID, job.ID, updatedRaw)
		}
	}
	_ = s.control.UpdateScheduledRunThread(runID, threadID)

	if sessionMode == store.SessionModeNewThread && payload.KeepRecentThreads > 0 {
		s.archiveOldScheduledThreads(tc, job.ID, threadID, payload.KeepRecentThreads)
	}

	return s.dispatchAndAwaitAgentTurn(ctx, tc, threadID, prompt, payload.AutoApprove)
}

func (s *Service) resolveWorkspaceID(tc *tenant.Context, requested string) (string, error) {
	wsID := strings.TrimSpace(requested)
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return "", err
	}
	if wsID != "" {
		ws, ok := st.GetWorkspace(wsID)
		if !ok {
			return "", fmt.Errorf("%w: workspace %q not found", policy.ErrNotFound, wsID)
		}
		if _, _, err := s.policy.AuthorizeWorkspacePath(tc, ws.Path, ""); err != nil {
			return "", err
		}
		return wsID, nil
	}
	boot := st.Bootstrap()
	for _, w := range boot.Workspaces {
		if !w.Archived {
			if _, _, err := s.policy.AuthorizeWorkspacePath(tc, w.Path, ""); err == nil {
				return w.ID, nil
			}
		}
	}
	if len(boot.Workspaces) > 0 {
		return boot.Workspaces[0].ID, nil
	}
	if _, _, err := s.policy.AuthorizeWorkspacePath(tc, "", ""); err != nil {
		return "", err
	}
	return "", nil
}

func (s *Service) resolveAgentConfig(tc *tenant.Context, reqAgentID, reqModel, reqEffort string) (string, string, string, error) {
	agentID := strings.TrimSpace(reqAgentID)
	var selected *store.AgentRecord
	if agentID == "" {
		if list, err := s.control.ListAgents(); err == nil {
			for _, ag := range list {
				if ag.Enabled && tc.AllowsAgent(ag.ID) && (!ag.AdminOnly || tc.IsAdmin()) {
					agentID = ag.ID
					selected = ag
					break
				}
			}
		}
		if agentID == "" {
			return "", "", "", errors.New("no enabled agent available")
		}
	} else {
		if !tc.AllowsAgent(agentID) {
			return "", "", "", fmt.Errorf("%w: %s", policy.ErrAgentDenied, agentID)
		}
		ag, err := s.control.GetAgent(agentID)
		if err != nil {
			return "", "", "", fmt.Errorf("%w: agent %q not found", policy.ErrNotFound, agentID)
		}
		if !ag.Enabled || (ag.AdminOnly && !tc.IsAdmin()) {
			return "", "", "", fmt.Errorf("%w: %s", policy.ErrAgentDenied, agentID)
		}
		selected = ag
	}

	var userDef *store.UserAgentDefault
	if pref, err := s.control.GetUserAgentDefault(tc.UserID, agentID); err == nil {
		userDef = pref
	}
	defModel, defEffort := store.ResolveAgentDefaults(selected, userDef)

	model := strings.TrimSpace(reqModel)
	if model == "" && defModel != "" && tc.AllowsModel(defModel) {
		model = defModel
	}
	if model != "" && !tc.AllowsModel(model) {
		return "", "", "", fmt.Errorf("%w: %s", policy.ErrModelDenied, model)
	}

	effort := strings.TrimSpace(reqEffort)
	if effort == "" {
		if defEffort != "" {
			effort = defEffort
		} else {
			effort = "medium"
		}
	}
	return agentID, model, effort, nil
}

func (s *Service) ensureScheduledThread(
	tc *tenant.Context,
	job *store.ScheduledJobRecord,
	payload *store.AgentTurnPayload,
	wsID, agentID, model, effort, sessionMode string,
	localTime time.Time,
) (string, error) {
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return "", err
	}

	if sessionMode == store.SessionModeReuse && strings.TrimSpace(payload.ThreadID) != "" {
		// A saved ID is only a hint. Never adopt a user conversation or another job's context.
		if existing, ok := st.GetThread(strings.TrimSpace(payload.ThreadID)); ok &&
			existing.ScheduledJobID == job.ID && !existing.Archived && !existing.Running &&
			existing.WorkspaceID == wsID && existing.AgentID == agentID && existing.Model == model &&
			existing.ThinkingEffort == effort && existing.Kind == "direct" && !s.actor.IsThreadActive(tc.UserID, existing.ID) {
			return existing.ID, nil
		}
	}

	title := fmt.Sprintf("[定时] %s", job.Name)
	if sessionMode == store.SessionModeNewThread {
		title = fmt.Sprintf("[定时] %s · %s", job.Name, localTime.Format("01-02 15:04"))
	}

	threadID := uuid.NewString()
	tv := projection.ThreadView{
		ScheduledJobID: job.ID,
		ID:             threadID,
		WorkspaceID:    wsID,
		Title:          title,
		Kind:           "direct",
		AgentID:        agentID,
		Model:          model,
		ThinkingEffort: effort,
		ACPSessions:    map[string]string{},
		Queue:          []projection.QueueItem{},
	}
	if _, err := s.journal.Append(tc, journal.EventThreadCreated, wsID, threadID, "", "scheduler", tv); err != nil {
		return "", err
	}

	if sessionMode == store.SessionModeReuse {
		payload.ThreadID = threadID
	}
	return threadID, nil
}

func (s *Service) archiveOldScheduledThreads(tc *tenant.Context, jobID, currentThreadID string, keepRecent int) {
	if keepRecent <= 0 {
		return
	}
	runs, err := s.control.ListScheduledRunsForJob(tc.UserID, jobID, 50)
	if err != nil {
		return
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return
	}
	seen := map[string]struct{}{currentThreadID: {}}
	kept := 1
	for _, r := range runs {
		tid := strings.TrimSpace(r.ThreadID)
		if tid == "" {
			continue
		}
		if _, dup := seen[tid]; dup {
			continue
		}
		seen[tid] = struct{}{}
		if kept < keepRecent {
			kept++
			continue
		}
		th, ok := st.GetThread(tid)
		if !ok || th.ScheduledJobID != jobID || th.Archived || th.Running {
			continue
		}
		_, _ = s.journal.Append(tc, journal.EventThreadUpdated, th.WorkspaceID, tid, "", "scheduler", map[string]any{
			"archived":          true,
			"autoArchived":      true,
			"preserveUpdatedAt": true,
		})
	}
}

func (s *Service) dispatchAndAwaitAgentTurn(
	ctx context.Context,
	tc *tenant.Context,
	threadID string,
	prompt string,
	autoApprove bool,
) execOutcome {
	if err := ctx.Err(); err != nil {
		return execOutcome{status: store.RunStatusCancelled, threadID: threadID, errText: err.Error()}
	}
	var events <-chan journal.Event
	var overflow <-chan struct{}
	if !autoApprove {
		sub, _, err := s.journal.Subscribe(tc.UserID, 1024)
		if err != nil {
			return execOutcome{status: store.RunStatusFailed, threadID: threadID, errText: err.Error()}
		}
		defer s.journal.Unsubscribe(sub)
		events, overflow = sub.Ch, sub.Done
	}
	run, err := s.actor.StartMessage(tc, threadID, prompt, autoApprove)
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, threadID: threadID, errText: err.Error()}
	}
	observing := false
	for {
		select {
		case <-run.Done:
			return s.collectAgentOutcome(tc.UserID, threadID, run.ID)
		case <-ctx.Done():
			select {
			case <-run.Done:
				return s.collectAgentOutcome(tc.UserID, threadID, run.ID)
			default:
			}
			run.Cancel()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return execOutcome{status: store.RunStatusFailed, threadID: threadID, errText: "run timed out"}
			}
			return execOutcome{status: store.RunStatusCancelled, threadID: threadID, errText: "run cancelled"}
		case <-overflow:
			run.Cancel()
			return execOutcome{status: store.RunStatusFailed, threadID: threadID, errText: "approval stream unavailable"}
		case ev := <-events:
			if ev.ThreadID != threadID {
				continue
			}
			if ev.Kind == journal.EventTurnUserMessage {
				observing = ev.TurnID == run.ID
			}
			if observing && ev.Kind == journal.EventTurnPermissionAsked {
				select {
				case <-run.Done:
					return s.collectAgentOutcome(tc.UserID, threadID, run.ID)
				default:
					s.autoDenyInteractivePermission(tc, ev)
				}
			}
		}
	}
}

func (s *Service) autoDenyInteractivePermission(tc *tenant.Context, ev journal.Event) {
	var p struct {
		RequestID string `json:"requestId"`
		Options   []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil || strings.TrimSpace(p.RequestID) == "" {
		return
	}
	resv, ok := s.policy.ReserveApproval(tc.UserID, p.RequestID)
	if !ok {
		return
	}
	rejectOption := ""
	for _, opt := range p.Options {
		k := strings.ToLower(opt.Kind)
		if strings.Contains(k, "reject") || strings.Contains(k, "deny") {
			rejectOption = opt.OptionID
			break
		}
	}
	_, _ = s.journal.Append(tc, journal.EventTurnPermissionDecided, ev.WorkspaceID, ev.ThreadID, ev.TurnID, "scheduler", map[string]string{
		"requestId": p.RequestID,
		"optionId":  rejectOption,
	})
	s.policy.CommitApproval(resv, rejectOption)
}

func (s *Service) collectAgentOutcome(userID int64, threadID, userTurnID string) execOutcome {
	st, err := s.proj.StateFor(userID)
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, threadID: threadID, errText: err.Error()}
	}
	page := st.ThreadSnapshot(threadID)
	var replies []*projection.TurnView
	for round := range projection.DialogueRounds(page.Turns) {
		if round[0].ID == userTurnID {
			replies = round[1:]
			break
		}
	}
	var parts []string
	lastStatus := store.RunStatusSucceeded
	lastErr := ""

	err = page.VisitText(context.Background(), replies, func(t *projection.TurnView) bool {
		if txt := strings.TrimSpace(t.Content); txt != "" {
			parts = append(parts, txt)
		}
		switch t.Status {
		case "paused", "blocked", "limited":
			lastStatus = store.RunStatusFailed
			if lastErr == "" {
				lastErr = "agent turn " + t.Status
			}
		case "error":
			lastStatus = store.RunStatusFailed
			if lastErr == "" {
				lastErr = truncateRunText(strings.TrimSpace(t.Content), 400)
				if lastErr == "" {
					lastErr = "agent turn failed"
				}
			}
		case "cancelled", "interrupted":
			lastStatus = store.RunStatusCancelled
			if lastErr == "" {
				lastErr = "agent turn cancelled"
			}
		}
		return true
	})
	if err != nil {
		return execOutcome{status: store.RunStatusFailed, threadID: threadID, errText: err.Error()}
	}

	body := strings.Join(parts, "\n\n---\n\n")
	if len(replies) == 0 {
		lastStatus = store.RunStatusFailed
		lastErr = "agent did not complete a reply"
	}

	return execOutcome{
		status:       lastStatus,
		threadID:     threadID,
		bodyMarkdown: body,
		summary:      truncateRunText(body, 600),
		errText:      lastErr,
	}
}
