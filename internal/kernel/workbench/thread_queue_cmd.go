package workbench

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
)

// Compare the complete displayed queue under the dequeue lock. A stale edit
// cannot replace a newly added message or resurrect an already executing one.
func (s *Service) threadQueueRevise(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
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
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, p.ThreadID, true); err != nil {
			return nil, err
		}
	}
	var seq uint64
	err := s.actor.WithThreadLock(ownerUserID, p.ThreadID, func() error {
		st, err := s.proj.StateFor(ownerUserID)
		if err != nil {
			return err
		}
		th, ok := st.GetThread(p.ThreadID)
		if !ok || !slices.EqualFunc(th.Queue, p.Expected, func(a, b projection.QueueItem) bool {
			if ownerUserID != tc.UserID {
				return a.ID == b.ID && share.RedactText(a.Content) == b.Content
			}
			return a.ID == b.ID && a.Content == b.Content
		}) {
			return fmt.Errorf("%w: queue changed", policy.ErrInvalidInput)
		}
		q := th.Queue
		i := slices.IndexFunc(q, func(it projection.QueueItem) bool { return it.ID == p.ItemID })
		if i < 0 {
			return fmt.Errorf("%w: queue item missing", policy.ErrNotFound)
		}
		if ownerUserID != tc.UserID && q[i].SenderUserID != tc.UserID {
			return tenant.ErrForbidden
		}
		if p.Content != nil {
			text := strings.TrimSpace(*p.Content)
			if text == "" {
				return fmt.Errorf("%w: empty message", policy.ErrInvalidInput)
			}
			if err := s.actor.ReviseQueueItemForOwner(ownerUserID, tc, th, &q[i], text); err != nil {
				return err
			}
		} else {
			n := *p.Position
			if n < 0 || n >= len(q) {
				return fmt.Errorf("%w: invalid position", policy.ErrInvalidInput)
			}
			item := q[i]
			q = slices.Insert(slices.Delete(q, i, i+1), n, item)
		}
		ev, err := s.journal.AppendForUser(ownerUserID, journal.EventTurnQueueRevised, th.WorkspaceID, th.ID, "", tc.Username, map[string]any{"items": q})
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

func (s *Service) threadQueuePrioritize(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID  string `json:"threadId"`
		ItemID    string `json:"itemId"`
		Interrupt bool   `json:"interrupt"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, p.ThreadID, true); err != nil {
			return nil, err
		}
	}
	seq, noop, err := s.actor.PrioritizeQueuedMessageForOwner(ownerUserID, tc, p.ThreadID, p.ItemID, p.Interrupt)
	if err != nil {
		return nil, err
	}
	if noop {
		return map[string]any{"ok": true, "noop": true}, nil
	}
	return map[string]any{"ok": true, "seq": seq}, nil
}

func (s *Service) threadQueueRemove(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
		ItemID   string `json:"itemId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, p.ThreadID, true); err != nil {
			return nil, err
		}
	}
	seq, removed, err := s.actor.RemoveQueuedMessageForOwner(ownerUserID, tc, p.ThreadID, p.ItemID)
	if err != nil {
		return nil, err
	}
	if !removed {
		return map[string]any{"ok": true, "noop": true}, nil
	}
	return map[string]any{"ok": true, "seq": seq}, nil
}

func (s *Service) threadQueueClear(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ThreadID) == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, p.ThreadID, true); err != nil {
			return nil, err
		}
	}
	seq, cleared, err := s.actor.ClearQueuedMessagesForOwner(ownerUserID, tc, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if cleared == 0 {
		return map[string]any{"ok": true, "noop": true}, nil
	}
	return map[string]any{"ok": true, "seq": seq}, nil
}

func (s *Service) threadQueueUndo(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		ThreadID string `json:"threadId"`
		Seq      uint64 `json:"seq"`
	}
	if err := decodePayload(raw, &req); err != nil {
		return nil, err
	}
	if ownerUserID != tc.UserID {
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, req.ThreadID, true); err != nil {
			return nil, err
		}
	}
	items, err := s.actor.UndoClearForOwner(ownerUserID, tc, req.ThreadID, req.Seq)
	return map[string]any{"review": items}, err
}

func (s *Service) permissionDecide(ownerUserID int64, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID  string                   `json:"threadId"`
		TurnID    string                   `json:"turnId"`
		RequestID string                   `json:"requestId"`
		OptionID  string                   `json:"optionId"`
		Project   *policy.ProjectSelection `json:"project,omitempty"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.RequestID) == "" {
		return nil, fmt.Errorf("%w: requestId required", policy.ErrInvalidInput)
	}
	reqID := strings.TrimSpace(p.RequestID)
	// Pre-authorize cross-tenant thread access BEFORE probing ReserveApproval when threadId
	// is supplied, preventing unauthorized callers from using 404 vs 403 as a requestId oracle.
	if ownerUserID != tc.UserID {
		if strings.TrimSpace(p.ThreadID) == "" {
			return nil, tenant.ErrForbidden
		}
		if _, _, err := s.authorizeThreadAccess(ownerUserID, tc, p.ThreadID, true); err != nil {
			return nil, err
		}
	}
	// Reserve the pending approval first without releasing the waiting agent so
	// persistence failures leave the approval blocked and safely retryable.
	resv, ok := s.policy.ReserveApproval(ownerUserID, reqID)
	if !ok {
		return nil, fmt.Errorf("%w: pending permission request not found", policy.ErrNotFound)
	}
	committed := false
	defer func() {
		if !committed {
			s.policy.RestoreApproval(resv)
		}
	}()

	if ownerUserID != tc.UserID {
		// Cross-tenant collaborators can NEVER decide isolated/project/directory approvals.
		if resv.TriggeredByUserID != tc.UserID || resv.ThreadID != strings.TrimSpace(p.ThreadID) ||
			resv.IsRestrictedApproval() || p.Project != nil {
			return nil, tenant.ErrForbidden
		}
	}

	if err := resv.SelectProject(p.OptionID, p.Project); err != nil {
		return nil, err
	}
	authWorkspaceID := resv.WorkspaceID
	authThreadID := resv.ThreadID
	authTurnID := resv.TurnID
	if authThreadID == "" {
		authThreadID = strings.TrimSpace(p.ThreadID)
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return nil, err
	}
	if authThreadID != "" && (authTurnID == "" || authWorkspaceID == "") {
		if turns := st.ThreadSnapshot(authThreadID).Turns; len(turns) > 0 {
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

	decision := map[string]any{
		"requestId":        reqID,
		"optionId":         p.OptionID,
		"resolvedByUserId": tc.UserID,
		"resolvedByName":   share.ContextDisplayName(tc),
	}
	if p.Project != nil {
		decision["project"] = p.Project
	}
	var ev journal.Event
	if thread, ok := st.GetThread(authThreadID); ok && thread.ScheduledJobID != "" {
		if ownerUserID != tc.UserID || s.scheduler == nil {
			return nil, policy.ErrNotFound
		}
		seq, checkErr := s.scheduler.AgendaApproval(tc, authThreadID, authTurnID, reqID)
		if checkErr != nil {
			return nil, checkErr
		}
		ev, err = s.journal.AppendAtSeq(ownerUserID, seq, journal.BatchEvent{Kind: journal.EventTurnPermissionDecided, WorkspaceID: authWorkspaceID, ThreadID: authThreadID, TurnID: authTurnID, ActorID: tc.Username, Payload: decision})
	} else {
		ev, err = s.journal.AppendForUser(ownerUserID, journal.EventTurnPermissionDecided, authWorkspaceID, authThreadID, authTurnID, tc.Username, decision)
	}
	if err != nil {
		return nil, err
	}
	committed = true
	resolved := s.policy.CommitApproval(resv, p.OptionID)
	return map[string]any{"resolved": resolved, "seq": ev.Seq}, nil
}
