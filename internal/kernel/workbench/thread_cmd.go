package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) threadCreate(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID       string   `json:"workspaceId"`
		Title             string   `json:"title"`
		Kind              string   `json:"kind"`
		AgentID           string   `json:"agentId"`
		Model             string   `json:"model"`
		Mode              string   `json:"mode"`
		FastMode          string   `json:"fastMode"`
		ThinkingEffort    string   `json:"thinkingEffort"`
		PermissionProfile string   `json:"permissionProfile"`
		AutoApprove       *bool    `json:"autoApprove"`
		GroupMode         string   `json:"groupMode"`
		GroupHostID       string   `json:"groupHostId"`
		GroupMembers      []string `json:"groupMembers"`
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
	crossTenant := ownerUserID != tc.UserID
	p.WorkspaceID = strings.TrimSpace(p.WorkspaceID)
	if crossTenant {
		if _, _, err := s.ResolveWorkspaceDirForOwner(ownerUserID, tc, p.WorkspaceID, true); err != nil {
			return nil, err
		}
	} else if p.WorkspaceID != "" {
		st, err := s.proj.StateFor(ownerUserID)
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
				if crossTenant && ag.IsIsolated() {
					continue
				}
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
		if selectedAgent != nil && ((selectedAgent.AdminOnly && !tc.IsAdmin()) || (crossTenant && selectedAgent.IsIsolated())) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, p.AgentID)
		}
	}
	if p.GroupHostID != "" {
		if !tc.AllowsAgent(p.GroupHostID) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, p.GroupHostID)
		}
		if crossTenant {
			if ag, err := s.control.GetAgent(p.GroupHostID); err == nil && ag != nil && (ag.IsIsolated() || (ag.AdminOnly && !tc.IsAdmin())) {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, p.GroupHostID)
			}
		}
	}
	for _, mid := range p.GroupMembers {
		if !tc.AllowsAgent(mid) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, mid)
		}
		if crossTenant {
			if ag, err := s.control.GetAgent(mid); err == nil && ag != nil && (ag.IsIsolated() || (ag.AdminOnly && !tc.IsAdmin())) {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, mid)
			}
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
	titleSource := projection.TitleSourceManual
	if projection.IsPlaceholderTitle(p.Title) {
		titleSource = projection.TitleSourcePlaceholder
	}
	tv := projection.ThreadView{
		ID: id, WorkspaceID: p.WorkspaceID, Title: p.Title, TitleSource: titleSource, Kind: p.Kind,
		AgentID: p.AgentID, Model: p.Model, Mode: p.Mode, PermissionProfile: sandbox.Automatic, AutoApprove: true, ThinkingEffort: effort,
		FastMode:  p.FastMode,
		GroupMode: p.GroupMode, GroupHostID: p.GroupHostID, GroupMembers: p.GroupMembers,
		CreatedByUserID: tc.UserID,
		ACPSessions:     map[string]string{},
		Queue:           []projection.QueueItem{},
	}
	ev, err := s.journal.AppendForUser(ownerUserID, journal.EventThreadCreated, p.WorkspaceID, id, "", tc.Username, tv)
	if err != nil {
		return nil, err
	}
	tv.CreatedSeq = ev.Seq
	tv.CreatedAt = ev.Timestamp
	tv.UpdatedAt = ev.Timestamp
	return map[string]any{"thread": tv, "seq": ev.Seq}, nil
}

func (s *Service) threadUpdate(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID          string    `json:"threadId"`
		WorkspaceID       *string   `json:"workspaceId"`
		Title             *string   `json:"title"`
		AgentID           *string   `json:"agentId"`
		Mode              *string   `json:"mode"`
		Model             *string   `json:"model"`
		FastMode          *string   `json:"fastMode"`
		ThinkingEffort    *string   `json:"thinkingEffort"`
		PermissionProfile *string   `json:"permissionProfile"`
		AutoApprove       *bool     `json:"autoApprove"`
		Pinned            *bool     `json:"pinned"`
		Archived          *bool     `json:"archived"`
		GroupMode         *string   `json:"groupMode"`
		GroupHostID       *string   `json:"groupHostId"`
		GroupMembers      *[]string `json:"groupMembers"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(p.ThreadID)
	if tid == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, tid, true); err != nil {
			return nil, err
		}
		// Cross-tenant collaborate may ONLY rename the thread title.
		if p.WorkspaceID != nil || p.AgentID != nil || p.Mode != nil || p.Model != nil ||
			p.FastMode != nil || p.ThinkingEffort != nil || p.PermissionProfile != nil ||
			p.AutoApprove != nil || p.Pinned != nil || p.Archived != nil ||
			p.GroupMode != nil || p.GroupHostID != nil || p.GroupMembers != nil {
			return nil, tenant.ErrForbidden
		}
		if p.Title == nil {
			return map[string]any{"ok": true}, nil
		}
		src := projection.TitleSourceManual
		if projection.IsPlaceholderTitle(*p.Title) {
			src = projection.TitleSourcePlaceholder
		}
		ev, err := s.journal.AppendForUser(ownerUserID, journal.EventThreadUpdated, "", tid, "", tc.Username, map[string]any{
			"title":       *p.Title,
			"titleSource": src,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "seq": ev.Seq}, nil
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
		if projection.IsPlaceholderTitle(*p.Title) {
			patch["titleSource"] = projection.TitleSourcePlaceholder
		} else {
			patch["titleSource"] = projection.TitleSourceManual
		}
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
	if p.AutoApprove != nil || p.PermissionProfile != nil || workspaceSwitched {
		patch["permissionProfile"] = sandbox.Automatic
		patch["autoApprove"] = true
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
		patch["directory"] = nil
		var ev journal.Event
		appendPatch := func() error {
			var appendErr error
			ev, appendErr = s.journal.Append(tc, journal.EventThreadUpdated, "", tid, "", tc.Username, patch)
			return appendErr
		}
		var err error
		switch {
		case workspaceSwitched:
			// Switching workspace changes the root CWD and sandbox mounts; evict all
			// pooled ACP connections and clear session IDs atomically with session-generation
			// invalidation so an outgoing turn cannot restore an old workspace's session.
			patch["acpSessionId"] = ""
			patch["acpSessions"] = map[string]string{}
			if s.actor != nil {
				err = s.actor.ResetThreadAndRun(tc, tid, appendPatch)
			} else {
				err = appendPatch()
			}
		case s.actor != nil:
			// Hot-swapping the thread's agent keeps per-agent sessions and lets any
			// in-flight turn finish uninterrupted; serialize under the thread lock so
			// the switch commits before another prompt can be promoted from the queue.
			err = s.actor.WithThreadLock(tc.UserID, tid, appendPatch)
		default:
			err = appendPatch()
		}
		if err != nil {
			return nil, err
		}
		if !workspaceSwitched && s.actor != nil && (patch["permissionProfile"] == sandbox.Automatic || patch["autoApprove"] == true) {
			s.actor.ApprovePendingTools(tc, tid)
		}
		return map[string]any{"ok": true, "seq": ev.Seq}, nil
	}

	ev, err := s.journal.Append(tc, journal.EventThreadUpdated, "", tid, "", tc.Username, patch)
	if err != nil {
		return nil, err
	}
	if s.actor != nil && (patch["permissionProfile"] == sandbox.Automatic || patch["autoApprove"] == true) {
		s.actor.ApprovePendingTools(tc, tid)
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) threadDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ThreadID) == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	var deletedTitle string
	var affected []int64
	if st, err := s.proj.StateFor(tc.UserID); err == nil {
		if th, ok := st.GetThread(p.ThreadID); ok {
			deletedTitle = th.Title
			if s.shares != nil {
				for _, r := range s.shares.RecipientsForThread(tc.UserID, th.ID, th.WorkspaceID, th.CreatedSeq) {
					affected = append(affected, r.UserID)
				}
			}
		}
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
	if s.control != nil {
		_ = s.control.DeleteThreadSharesByThread(tc.UserID, p.ThreadID)
	}
	if s.shares != nil {
		s.shares.DeleteThread(tc.UserID, p.ThreadID)
	}
	if s.shareNotifier != nil && len(affected) > 0 {
		s.shareNotifier.NotifyShareControl(affected, share.ControlEvent{
			Kind:          journal.EventShareRevoked,
			TargetType:    store.ShareTargetThread,
			TargetID:      p.ThreadID,
			OwnerUserID:   tc.UserID,
			OwnerUsername: tc.Username,
			OwnerName:     share.ContextDisplayName(tc),
			Title:         deletedTitle,
		})
	}
	return map[string]any{"ok": true, "seq": ev.Seq}, nil
}

func (s *Service) threadSend(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p actor.MessageRequest
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	res, err := s.actor.SubmitMessage(tc, p)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"ok":     true,
		"queued": res.Queued,
	}
	if res.HumanOnly {
		out["humanOnly"] = true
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

func (s *Service) threadCancel(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, p.ThreadID, true); err != nil {
			return nil, err
		}
		if err := s.actor.CancelAsCollaborator(ownerUserID, tc.UserID, p.ThreadID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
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

// threadFork branches an existing thread up to upToTurnId (or the latest turn if omitted)
// into a new independent thread preserving all prior turns.
func (s *Service) threadFork(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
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
	upTo := strings.TrimSpace(p.UpToTurnID)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return nil, err
		}
		src, count, seq := st.ForkPoint(srcID, upTo, p.ExcludeTurn)
		if src == nil {
			return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
		}
		if count < 0 {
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

		targetID := src.WorkspaceID
		if ws, ok := st.GetWorkspace(targetID); ok && !usableForkWorkspace(tc, ws) {
			targetID = s.privateForkWorkspace(tc, st)
			if targetID == "" {
				return nil, fmt.Errorf("%w: 请先创建可用的个人工作区", policy.ErrInvalidInput)
			}
		}
		now := time.Now().UTC()
		newID := uuid.NewString()
		tv := projection.ThreadView{
			ID:                newID,
			WorkspaceID:       targetID,
			Title:             title,
			Kind:              src.Kind,
			AgentID:           src.AgentID,
			Mode:              src.Mode,
			Model:             src.Model,
			ThinkingEffort:    src.ThinkingEffort,
			FastMode:          src.FastMode,
			PermissionProfile: sandbox.Automatic, AutoApprove: true,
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

		// A concurrent deletion can change which messages the prefix includes.
		// Revalidate the boundary instead of copying past the selected turn.
		ev, err := s.journal.AppendAtSeq(tc.UserID, seq, journal.BatchEvent{
			Kind: journal.EventThreadForked, WorkspaceID: targetID, ThreadID: newID,
			ActorID: tc.Username, Timestamp: now, Payload: projection.ThreadFork{ThreadView: tv, CopiedTurns: count},
		})
		if errors.Is(err, journal.ErrSequenceChanged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"thread": tv, "copiedTurns": count, "seq": ev.Seq}, nil
	}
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
	turns := st.ThreadSnapshot(tid).Turns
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

func (s *Service) threadTitleGenerate(ctx context.Context, ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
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
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, tid, true); err != nil {
			return nil, err
		}
		title, err := s.actor.GenerateThreadTitleForOwner(ctx, ownerUserID, tc, tid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"title": title}, nil
	}
	title, err := s.actor.GenerateThreadTitle(ctx, tc, tid)
	if err != nil {
		return nil, err
	}
	return map[string]any{"title": title}, nil
}
