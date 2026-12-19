package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) threadCreate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID    string   `json:"workspaceId"`
		Title          string   `json:"title"`
		Kind           string   `json:"kind"`
		AgentID        string   `json:"agentId"`
		Model          string   `json:"model"`
		Mode           string   `json:"mode"`
		FastMode       string   `json:"fastMode"`
		ThinkingEffort string   `json:"thinkingEffort"`
		AutoApprove    bool     `json:"autoApprove"`
		GroupMode      string   `json:"groupMode"`
		GroupHostID    string   `json:"groupHostId"`
		GroupMembers   []string `json:"groupMembers"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if p.Kind == "" {
		p.Kind = "direct"
	}
	if p.Kind != "direct" && p.Kind != "group" {
		return nil, fmt.Errorf("%w: invalid thread kind", policy.ErrInvalidInput)
	}
	p.WorkspaceID = strings.TrimSpace(p.WorkspaceID)
	if p.WorkspaceID != "" {
		st, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return nil, err
		}
		if _, ok := st.GetWorkspace(p.WorkspaceID); !ok {
			return nil, fmt.Errorf("%w: workspace %q not found", policy.ErrNotFound, p.WorkspaceID)
		}
	}
	if p.Title == "" {
		if p.Kind == "group" {
			p.Title = "多智能体协作组"
		} else {
			p.Title = "新对话"
		}
	}
	var selectedAgent *store.AgentRecord
	if p.AgentID == "" {
		if list, err := s.control.ListAgents(); err == nil {
			for _, ag := range list {
				if ag.Enabled && tc.AllowsAgent(ag.ID) && (!ag.AdminOnly || tc.IsAdmin()) {
					p.AgentID = ag.ID
					selectedAgent = ag
					break
				}
			}
		}
	}
	if p.AgentID != "" {
		if !tc.AllowsAgent(p.AgentID) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, p.AgentID)
		}
		if selectedAgent == nil {
			if ag, err := s.control.GetAgent(p.AgentID); err == nil {
				selectedAgent = ag
			}
		}
		if selectedAgent != nil && selectedAgent.AdminOnly && !tc.IsAdmin() {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, p.AgentID)
		}
	}
	if p.GroupHostID != "" && !tc.AllowsAgent(p.GroupHostID) {
		return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, p.GroupHostID)
	}
	for _, mid := range p.GroupMembers {
		if !tc.AllowsAgent(mid) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, mid)
		}
	}

	var userDef *store.UserAgentDefault
	if p.AgentID != "" && s.control != nil {
		if pref, err := s.control.GetUserAgentDefault(tc.UserID, p.AgentID); err == nil {
			userDef = pref
		}
	}
	defModel, defEffort := store.ResolveAgentDefaults(selectedAgent, userDef)
	p.Model = strings.TrimSpace(p.Model)
	if p.Model == "" && defModel != "" && tc.AllowsModel(defModel) {
		p.Model = defModel
	}
	if p.Model != "" && !tc.AllowsModel(p.Model) {
		return nil, fmt.Errorf("%w: %s", policy.ErrModelDenied, p.Model)
	}

	if p.FastMode != "" && p.FastMode != "on" && p.FastMode != "off" {
		return nil, fmt.Errorf("invalid fastMode")
	}
	effort := strings.TrimSpace(p.ThinkingEffort)
	if effort == "" {
		if defEffort != "" {
			effort = defEffort
		} else if userDef == nil || userDef.DefaultEffort == nil {
			effort = "medium"
		}
	}
	id := uuid.NewString()
	tv := projection.ThreadView{
		ID: id, WorkspaceID: p.WorkspaceID, Title: p.Title, Kind: p.Kind,
		AgentID: p.AgentID, Model: p.Model, Mode: p.Mode, AutoApprove: p.AutoApprove, ThinkingEffort: effort,
		FastMode:  p.FastMode,
		GroupMode: p.GroupMode, GroupHostID: p.GroupHostID, GroupMembers: p.GroupMembers,
		ACPSessions: map[string]string{},
		Queue:       []projection.QueueItem{},
	}
	ev, err := s.journal.Append(tc, journal.EventThreadCreated, p.WorkspaceID, id, "", tc.Username, tv)
	if err != nil {
		return nil, err
	}
	tv.CreatedAt = ev.Timestamp
	tv.UpdatedAt = ev.Timestamp
	return map[string]any{"thread": tv, "seq": ev.Seq}, nil
}

func (s *Service) threadUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID       string    `json:"threadId"`
		WorkspaceID    *string   `json:"workspaceId"`
		Title          *string   `json:"title"`
		AgentID        *string   `json:"agentId"`
		Mode           *string   `json:"mode"`
		Model          *string   `json:"model"`
		FastMode       *string   `json:"fastMode"`
		ThinkingEffort *string   `json:"thinkingEffort"`
		AutoApprove    *bool     `json:"autoApprove"`
		Pinned         *bool     `json:"pinned"`
		Archived       *bool     `json:"archived"`
		GroupMode      *string   `json:"groupMode"`
		GroupHostID    *string   `json:"groupHostId"`
		GroupMembers   *[]string `json:"groupMembers"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(p.ThreadID)
	if tid == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	cur, ok := st.GetThread(tid)
	if !ok {
		return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}

	// Strict field whitelist: clients can NEVER overwrite internal acpSessionId / acpSessions.
	patch := map[string]any{}
	agentSwitched := false
	workspaceSwitched := false
	if p.WorkspaceID != nil {
		targetWS := strings.TrimSpace(*p.WorkspaceID)
		if targetWS == "" {
			return nil, fmt.Errorf("%w: workspaceId cannot be empty", policy.ErrInvalidInput)
		}
		if _, ok := st.GetWorkspace(targetWS); !ok {
			return nil, fmt.Errorf("%w: workspace %q not found", policy.ErrNotFound, targetWS)
		}
		if targetWS != cur.WorkspaceID {
			workspaceSwitched = true
			patch["workspaceId"] = targetWS
		}
	}
	if p.Title != nil {
		patch["title"] = *p.Title
	}
	if p.AgentID != nil {
		if *p.AgentID != "" {
			if !tc.AllowsAgent(*p.AgentID) {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, *p.AgentID)
			}
			if ag, err := s.control.GetAgent(*p.AgentID); err == nil && ag.AdminOnly && !tc.IsAdmin() {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, *p.AgentID)
			}
		}
		if cur.Kind != "group" && *p.AgentID != "" && cur.AgentID != "" && *p.AgentID != cur.AgentID {
			agentSwitched = true
		}
		patch["agentId"] = *p.AgentID
	}
	if p.Mode != nil {
		patch["mode"] = *p.Mode
	}
	if p.Model != nil {
		if *p.Model != "" && !tc.AllowsModel(*p.Model) {
			return nil, fmt.Errorf("%w: %s", policy.ErrModelDenied, *p.Model)
		}
		patch["model"] = *p.Model
	}
	if agentSwitched {
		patch["fastMode"] = ""
	} else if p.FastMode != nil {
		if *p.FastMode != "" && *p.FastMode != "on" && *p.FastMode != "off" {
			return nil, fmt.Errorf("invalid fastMode")
		}
		patch["fastMode"] = *p.FastMode
	}
	if p.ThinkingEffort != nil {
		patch["thinkingEffort"] = *p.ThinkingEffort
	}
	if p.AutoApprove != nil {
		patch["autoApprove"] = *p.AutoApprove
	}
	if p.Pinned != nil {
		patch["pinned"] = *p.Pinned
	}
	if p.Archived != nil {
		patch["archived"] = *p.Archived
		if *p.Archived && len(patch) == 1 && p.GroupMode == nil && p.GroupHostID == nil && p.GroupMembers == nil {
			patch["preserveUpdatedAt"] = true
		}
	}
	if p.GroupMode != nil {
		if *p.GroupMode != "" && *p.GroupMode != "host" && *p.GroupMode != "free" {
			return nil, fmt.Errorf("%w: invalid groupMode", policy.ErrInvalidInput)
		}
		patch["groupMode"] = *p.GroupMode
	}
	if p.GroupHostID != nil {
		if *p.GroupHostID != "" && !tc.AllowsAgent(*p.GroupHostID) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, *p.GroupHostID)
		}
		patch["groupHostId"] = *p.GroupHostID
	}
	if p.GroupMembers != nil {
		for _, mid := range *p.GroupMembers {
			if !tc.AllowsAgent(mid) {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, mid)
			}
		}
		patch["groupMembers"] = *p.GroupMembers
	}

	if workspaceSwitched || agentSwitched {
		// A hot swap keeps per-agent sessions. Both paths must commit the
		// change before another prompt can be promoted from the queue.
		apply := s.actor.CancelThreadAndRun
		if workspaceSwitched {
			// Switching workspace changes the root CWD and sandbox/privacy mounts; evict all
			// pooled ACP connections and clear session IDs atomically with session-generation
			// invalidation so an outgoing turn cannot restore an old workspace's session.
			patch["acpSessionId"] = ""
			patch["acpSessions"] = map[string]string{}
			apply = s.actor.ResetThreadAndRun
		}
		var ev journal.Event
		err := apply(tc, tid, func() error {
			var appendErr error
			ev, appendErr = s.journal.Append(tc, journal.EventThreadUpdated, "", tid, "", tc.Username, patch)
			return appendErr
		})
		if err != nil {
			return nil, err
		}
		if p.AutoApprove != nil && *p.AutoApprove {
			if err := s.autoApprovePendingThread(tc, tid); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true, "seq": ev.Seq}, nil
	}

	ev, err := s.journal.Append(tc, journal.EventThreadUpdated, "", tid, "", tc.Username, patch)
	if err != nil {
		return nil, err
	}
	if p.AutoApprove != nil && *p.AutoApprove {
		if err := s.autoApprovePendingThread(tc, tid); err != nil {
			return nil, err
		}
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

// Enabling automatic approval also resolves live ACP tool requests already waiting
// for the user. Decisions still pass through permissionDecide so the journal records them.
func (s *Service) autoApprovePendingThread(tc *tenant.Context, threadID string) error {
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return err
	}
	turns, _ := st.ThreadTimeline(threadID)
	for _, turn := range turns {
		for _, perm := range turn.Permissions {
			if perm.Status != "pending" || perm.ToolCallID == "" {
				continue
			}
			for _, option := range perm.Options {
				if option["kind"] != "allow_once" {
					continue
				}
				optionID, _ := option["optionId"].(string)
				if optionID == "" {
					continue
				}
				payload, err := json.Marshal(map[string]string{
					"threadId": threadID, "turnId": turn.ID,
					"requestId": perm.RequestID, "optionId": optionID,
				})
				if err != nil {
					return err
				}
				if _, err := s.permissionDecide(tc, payload); err != nil && !errors.Is(err, policy.ErrNotFound) {
					return err
				}
				break
			}
		}
	}
	return nil
}

func (s *Service) threadDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ThreadID) == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	var ev journal.Event
	err := s.actor.ResetThreadAndRun(tc, p.ThreadID, func() error {
		var appendErr error
		ev, appendErr = s.journal.Append(tc, journal.EventThreadDeleted, "", p.ThreadID, "", tc.Username, p)
		return appendErr
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) threadSend(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID  string `json:"threadId"`
		Content   string `json:"content"`
		Interrupt bool   `json:"interrupt"`
		ClientID  string `json:"clientId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	res, err := s.actor.SendMessageWithID(tc, p.ThreadID, p.Content, p.Interrupt, p.ClientID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"ok":     true,
		"queued": res.Queued,
	}
	if res.TurnID != "" {
		out["turnId"] = res.TurnID
	}
	if res.QueueItemID != "" {
		out["queueItemId"] = res.QueueItemID
	}
	if res.Duplicate {
		out["duplicate"] = true
	}
	return out, nil
}

func (s *Service) threadCancel(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	s.actor.Cancel(tc, p.ThreadID)
	return map[string]any{"ok": true}, nil
}

func (s *Service) threadReview(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID    string   `json:"threadId"`
		ThreadIDs   []string `json:"threadIds"`
		ReviewedSeq uint64   `json:"reviewedSeq"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(p.ThreadIDs)+1)
	seen := map[string]struct{}{}
	if tid := strings.TrimSpace(p.ThreadID); tid != "" {
		ids = append(ids, tid)
		seen[tid] = struct{}{}
	}
	for _, rawID := range p.ThreadIDs {
		tid := strings.TrimSpace(rawID)
		if tid == "" {
			continue
		}
		if _, dup := seen[tid]; dup {
			continue
		}
		seen[tid] = struct{}{}
		ids = append(ids, tid)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: threadId or threadIds required", policy.ErrInvalidInput)
	}

	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	var lastSeq uint64
	updated := 0
	for _, tid := range ids {
		cur, ok := st.GetThread(tid)
		if !ok {
			continue
		}
		targetSeq := cur.LastCompletedSeq
		if p.ReviewedSeq > targetSeq {
			targetSeq = p.ReviewedSeq
		}
		if targetSeq == 0 || targetSeq <= cur.ReviewedSeq {
			continue
		}
		ev, err := s.journal.Append(tc, journal.EventThreadUpdated, cur.WorkspaceID, tid, "", tc.Username, map[string]any{
			"reviewedSeq":       targetSeq,
			"preserveUpdatedAt": true,
		})
		if err != nil {
			return nil, err
		}
		lastSeq = ev.Seq
		updated++
	}
	return map[string]any{"ok": true, "updated": updated, "seq": lastSeq}, nil
}

// Compare the complete displayed queue under the dequeue lock. A stale edit
// cannot replace a newly added message or resurrect an already executing one.
func (s *Service) threadQueueRevise(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string                 `json:"threadId"`
		Expected []projection.QueueItem `json:"expected"`
		ItemID   string                 `json:"itemId"`
		Content  *string                `json:"content"`
		Position *int                   `json:"position"`
	}
	if err := decodePayload(raw, &p); err != nil || p.ThreadID == "" || p.ItemID == "" || (p.Content == nil) == (p.Position == nil) {
		return nil, fmt.Errorf("%w: invalid queue change", policy.ErrInvalidInput)
	}
	var seq uint64
	err := s.actor.WithThreadLock(tc.UserID, p.ThreadID, func() error {
		st, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return err
		}
		th, ok := st.GetThread(p.ThreadID)
		if !ok || !slices.Equal(th.Queue, p.Expected) {
			return fmt.Errorf("%w: queue changed", policy.ErrInvalidInput)
		}
		q := th.Queue
		i := slices.IndexFunc(q, func(it projection.QueueItem) bool { return it.ID == p.ItemID })
		if i < 0 {
			return fmt.Errorf("%w: queue item missing", policy.ErrNotFound)
		}
		if p.Content != nil {
			text := strings.TrimSpace(*p.Content)
			if text == "" {
				return fmt.Errorf("%w: empty message", policy.ErrInvalidInput)
			}
			q[i].Content = text
		} else {
			n := *p.Position
			if n < 0 || n >= len(q) {
				return fmt.Errorf("%w: invalid position", policy.ErrInvalidInput)
			}
			item := q[i]
			q = slices.Insert(slices.Delete(q, i, i+1), n, item)
		}
		ev, err := s.journal.Append(tc, journal.EventTurnQueueRevised, th.WorkspaceID, th.ID, "", tc.Username, map[string]any{"items": q})
		if err == nil {
			seq = ev.Seq
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"seq": seq}, nil
}

func (s *Service) threadQueuePrioritize(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID  string `json:"threadId"`
		ItemID    string `json:"itemId"`
		Interrupt bool   `json:"interrupt"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	seq, noop, err := s.actor.PrioritizeQueuedMessage(tc, p.ThreadID, p.ItemID, p.Interrupt)
	if err != nil {
		return nil, err
	}
	if noop {
		return map[string]any{"ok": true, "noop": true}, nil
	}
	return map[string]any{"ok": true, "seq": seq}, nil
}

func (s *Service) threadQueueRemove(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
		ItemID   string `json:"itemId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	seq, removed, err := s.actor.RemoveQueuedMessage(tc, p.ThreadID, p.ItemID)
	if err != nil {
		return nil, err
	}
	if !removed {
		return map[string]any{"ok": true, "noop": true}, nil
	}
	return map[string]any{"ok": true, "seq": seq}, nil
}

func (s *Service) threadQueueClear(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ThreadID) == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	seq, cleared, err := s.actor.ClearQueuedMessages(tc, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if cleared == 0 {
		return map[string]any{"ok": true, "noop": true}, nil
	}
	return map[string]any{"ok": true, "seq": seq}, nil
}

func (s *Service) permissionDecide(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID  string `json:"threadId"`
		TurnID    string `json:"turnId"`
		RequestID string `json:"requestId"`
		OptionID  string `json:"optionId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.RequestID) == "" {
		return nil, fmt.Errorf("%w: requestId required", policy.ErrInvalidInput)
	}
	reqID := strings.TrimSpace(p.RequestID)
	// Reserve the pending approval first without releasing the waiting agent so
	// persistence failures leave the approval blocked and safely retryable.
	resv, ok := s.policy.ReserveApproval(tc.UserID, reqID)
	if !ok {
		return nil, fmt.Errorf("%w: pending permission request not found", policy.ErrNotFound)
	}
	committed := false
	defer func() {
		if !committed {
			s.policy.RestoreApproval(resv)
		}
	}()

	authWorkspaceID := resv.WorkspaceID
	authThreadID := resv.ThreadID
	authTurnID := resv.TurnID
	if authThreadID == "" {
		authThreadID = strings.TrimSpace(p.ThreadID)
	}
	if authThreadID != "" && (authTurnID == "" || authWorkspaceID == "") {
		st, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return nil, err
		}
		if turns, _ := st.ThreadTimeline(authThreadID); len(turns) > 0 {
		scanTurns:
			for i := len(turns) - 1; i >= 0; i-- {
				t := turns[i]
				for _, perm := range t.Permissions {
					if perm.RequestID == reqID {
						if authTurnID == "" {
							authTurnID = t.ID
						}
						if authWorkspaceID == "" {
							authWorkspaceID = t.WorkspaceID
						}
						break scanTurns
					}
				}
			}
		}
		if authWorkspaceID == "" {
			if th, exists := st.GetThread(authThreadID); exists {
				authWorkspaceID = th.WorkspaceID
			}
		}
	}
	if authTurnID == "" {
		authTurnID = strings.TrimSpace(p.TurnID)
	}

	ev, err := s.journal.Append(tc, journal.EventTurnPermissionDecided, authWorkspaceID, authThreadID, authTurnID, tc.Username, map[string]string{
		"requestId": reqID, "optionId": p.OptionID,
	})
	if err != nil {
		return nil, err
	}
	committed = true
	resolved := s.policy.CommitApproval(resv, p.OptionID)
	return map[string]any{"resolved": resolved, "seq": ev.Seq}, nil
}

// threadFork branches an existing thread up to upToTurnId (or the latest turn if omitted)
// into a new independent thread preserving all prior turns.
func (s *Service) threadFork(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID    string `json:"threadId"`
		UpToTurnID  string `json:"upToTurnId"`
		ExcludeTurn bool   `json:"excludeTurn"`
		Title       string `json:"title"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	srcID := strings.TrimSpace(p.ThreadID)
	if srcID == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	src, ok := st.GetThread(srcID)
	if !ok {
		return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}

	turns, _ := st.ThreadTimeline(srcID)
	var copied []*projection.TurnView
	upTo := strings.TrimSpace(p.UpToTurnID)
	foundUpTo := upTo == ""
	for _, t := range turns {
		if upTo != "" && t.ID == upTo && p.ExcludeTurn {
			foundUpTo = true
			break
		}
		copied = append(copied, t)
		if upTo != "" && t.ID == upTo {
			foundUpTo = true
			break
		}
	}
	if !foundUpTo {
		return nil, fmt.Errorf("%w: turn %q not found", policy.ErrNotFound, upTo)
	}

	title := strings.TrimSpace(p.Title)
	if title == "" {
		base := strings.TrimSuffix(src.Title, " · 分支")
		if base == "" {
			base = "对话"
		}
		title = base + " · 分支"
	}

	now := time.Now().UTC()
	newID := uuid.NewString()
	tv := projection.ThreadView{
		ID:               newID,
		WorkspaceID:      src.WorkspaceID,
		Title:            title,
		Kind:             src.Kind,
		AgentID:          src.AgentID,
		Mode:             src.Mode,
		Model:            src.Model,
		ThinkingEffort:   src.ThinkingEffort,
		FastMode:         src.FastMode,
		AutoApprove:      src.AutoApprove,
		GroupMode:        src.GroupMode,
		GroupHostID:      src.GroupHostID,
		GroupMembers:     append([]string(nil), src.GroupMembers...),
		ParentThreadID:   src.ID,
		ForkedFromTurnID: upTo,
		ACPSessions:      map[string]string{},
		Queue:            []projection.QueueItem{},
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	batch := make([]journal.BatchEvent, 0, 2+len(copied)*4)
	batch = append(batch, journal.BatchEvent{
		Kind:        journal.EventThreadCreated,
		WorkspaceID: src.WorkspaceID,
		ThreadID:    newID,
		ActorID:     tc.Username,
		Payload:     tv,
		Timestamp:   now,
	})

	for _, t := range copied {
		turnID := uuid.NewString()
		turnWS := t.WorkspaceID
		if turnWS == "" && t.Snapshot != nil {
			turnWS = t.Snapshot.WorkspaceID
		}
		if turnWS == "" {
			turnWS = src.WorkspaceID
		}
		if t.Role == "user" {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnUserMessage,
				WorkspaceID: turnWS,
				ThreadID:    newID,
				TurnID:      turnID,
				ActorID:     t.ActorID,
				Payload:     map[string]string{"content": t.Content},
				Timestamp:   t.CreatedAt,
			})
			continue
		}
		actorID := t.ActorID
		if actorID == "" {
			actorID = src.AgentID
		}
		batch = append(batch, journal.BatchEvent{
			Kind:        journal.EventTurnStarted,
			WorkspaceID: turnWS,
			ThreadID:    newID,
			TurnID:      turnID,
			ActorID:     actorID,
			Payload:     map[string]string{"actorName": t.ActorName, "model": t.Model},
			Timestamp:   t.CreatedAt,
		})
		if t.Thinking != "" {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnThoughtDelta,
				WorkspaceID: turnWS,
				ThreadID:    newID,
				TurnID:      turnID,
				ActorID:     actorID,
				Payload:     map[string]string{"text": t.Thinking},
				Timestamp:   t.CreatedAt,
			})
		}
		if t.Content != "" {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnTextDelta,
				WorkspaceID: turnWS,
				ThreadID:    newID,
				TurnID:      turnID,
				ActorID:     actorID,
				Payload:     map[string]string{"text": t.Content},
				Timestamp:   t.CreatedAt,
			})
		}
		for _, tv := range t.Tools {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnToolEvent,
				WorkspaceID: turnWS,
				ThreadID:    newID,
				TurnID:      turnID,
				ActorID:     actorID,
				Payload:     compactToolForFork(tv),
				Timestamp:   t.CreatedAt,
			})
		}
		if len(t.Plan) > 0 {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnPlanUpdated,
				WorkspaceID: turnWS,
				ThreadID:    newID,
				TurnID:      turnID,
				ActorID:     actorID,
				Payload:     append([]projection.PlanStep(nil), t.Plan...),
				Timestamp:   t.CreatedAt,
			})
		}
		if t.Snapshot != nil {
			snapCopy := *t.Snapshot
			snapCopy.ID = uuid.NewString()
			if snapCopy.WorkspaceID == "" {
				snapCopy.WorkspaceID = turnWS
			}
			snapCopy.ThreadID = newID
			snapCopy.TurnID = turnID
			snapCopy.ChangedFiles = append([]string(nil), t.Snapshot.ChangedFiles...)
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventSnapshotCreated,
				WorkspaceID: snapCopy.WorkspaceID,
				ThreadID:    newID,
				TurnID:      turnID,
				ActorID:     actorID,
				Payload:     snapCopy,
				Timestamp:   t.CreatedAt,
			})
		}
		status := strings.TrimSpace(t.Status)
		switch status {
		case "done", "cancelled", "error":
		case "streaming":
			status = "cancelled"
		case "":
			status = "done"
		}
		batch = append(batch, journal.BatchEvent{
			Kind:        journal.EventTurnCompleted,
			WorkspaceID: turnWS,
			ThreadID:    newID,
			TurnID:      turnID,
			ActorID:     actorID,
			Payload: map[string]any{
				"status":       status,
				"inputTokens":  t.InputTokens,
				"outputTokens": t.OutputTokens,
				"contextSize":  t.ContextSize,
				"contextUsed":  t.ContextUsed,
				"costSource":   t.CostSource, "cachedReadTokens": t.CachedReadTokens,
				"costUsd":    t.CostUSD,
				"durationMs": t.DurationMs,
			},
			Timestamp: t.CreatedAt,
		})
	}

	// Preserve historical turn timestamps above while resetting the newly forked
	// thread's activity timestamp to its creation time so old conversations do not
	// immediately qualify for auto-archiving.
	if len(copied) > 0 {
		batch = append(batch, journal.BatchEvent{
			Kind:        journal.EventThreadUpdated,
			WorkspaceID: src.WorkspaceID,
			ThreadID:    newID,
			ActorID:     tc.Username,
			Payload:     map[string]any{},
			Timestamp:   now,
		})
	}

	evs, err := s.journal.AppendBatchForUser(tc.UserID, batch)
	if err != nil {
		return nil, err
	}
	var lastSeq uint64
	if len(evs) > 0 {
		lastSeq = evs[len(evs)-1].Seq
	}
	return map[string]any{"thread": tv, "copiedTurns": len(copied), "seq": lastSeq}, nil
}

// threadTurnDeleteLast removes the last dialogue exchange (assistant reply + preceding user prompt,
// or the single last turn if unpaired) via an immutable turn.deleted event and resets the ACP session.
func (s *Service) threadTurnDeleteLast(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(p.ThreadID)
	if tid == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	th, ok := st.GetThread(tid)
	if !ok {
		return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}
	turns, _ := st.ThreadTimeline(tid)
	if len(turns) == 0 {
		return map[string]any{"deletedTurnIds": []string{}, "ok": true}, nil
	}

	var toDelete []string
	targetID := strings.TrimSpace(p.TurnID)
	if targetID == "" {
		last := turns[len(turns)-1]
		toDelete = append(toDelete, last.ID)
		// If the last turn is an assistant reply paired with a preceding user message, delete the whole last exchange.
		if last.Role != "user" && len(turns) >= 2 && turns[len(turns)-2].Role == "user" {
			toDelete = append(toDelete, turns[len(turns)-2].ID)
		}
	} else {
		idx := -1
		for i := range turns {
			if turns[i].ID == targetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("%w: turn not found", policy.ErrNotFound)
		}
		toDelete = append(toDelete, turns[idx].ID)
		if turns[idx].Role != "user" && idx > 0 && turns[idx-1].Role == "user" && idx == len(turns)-1 {
			toDelete = append(toDelete, turns[idx-1].ID)
		} else if turns[idx].Role == "user" && idx+1 < len(turns) && turns[idx+1].Role != "user" && idx+1 == len(turns)-1 {
			toDelete = append(toDelete, turns[idx+1].ID)
		}
	}

	var ev journal.Event
	err = s.actor.ResetThreadAndRun(tc, tid, func() error {
		var appendErr error
		ev, appendErr = s.journal.Append(tc, journal.EventTurnDeleted, th.WorkspaceID, tid, "", tc.Username, map[string]any{
			"turnIds": toDelete,
		})
		return appendErr
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"deletedTurnIds": toDelete, "seq": ev.Seq}, nil
}

func (s *Service) threadTitleGenerate(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(p.ThreadID)
	if tid == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	title, err := s.actor.GenerateThreadTitle(ctx, tc, tid)
	if err != nil {
		return nil, err
	}
	return map[string]any{"title": title}, nil
}

var forkRetainedInputKeys = map[string]bool{
	"path": true, "file_path": true, "filepath": true, "target_file": true, "targetfile": true,
	"absolute_path": true, "absolutepath": true, "filename": true, "file": true,
	"destination": true, "source": true, "old_path": true, "new_path": true,
	"cwd": true, "workdir": true, "working_directory": true, "directory": true, "dir": true, "root": true,
	"searchpath": true, "directorypath": true,
	"command": true, "cmd": true, "commandline": true,
}

// compactToolForFork preserves lightweight tool metadata (paths, workdir, command line,
// and ask_question cards) when forking a thread so the forked branch retains objective
// workspace context without duplicating large file contents or command outputs.
func compactToolForFork(tv projection.ToolView) projection.ToolView {
	slim := projection.SlimToolView(tv)
	slim.RawOutput = nil
	if slim.RawInput != nil {
		// ask_question rawInput already preserved by SlimToolView.
		return slim
	}
	if m, ok := tv.RawInput.(map[string]any); ok {
		kept := map[string]any{}
		for k, v := range m {
			lk := strings.ToLower(strings.TrimSpace(k))
			if !forkRetainedInputKeys[lk] {
				continue
			}
			if s, ok := v.(string); ok && len(s) > 0 && len(s) <= 512 {
				kept[k] = s
			}
		}
		if len(kept) > 0 {
			slim.RawInput = kept
		}
	}
	return slim
}
