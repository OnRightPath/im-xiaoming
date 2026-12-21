package workbench

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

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
		if !ok || !slices.EqualFunc(th.Queue, p.Expected, func(a, b projection.QueueItem) bool {
			return a.ID == b.ID && a.Content == b.Content
		}) {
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
			if err := s.actor.ReviseQueueItem(tc, th, &q[i], text); err != nil {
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

	if err := resv.SelectProject(p.OptionID, p.Project); err != nil {
		return nil, err
	}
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

	decision := map[string]any{"requestId": reqID, "optionId": p.OptionID}
	if p.Project != nil {
		decision["project"] = p.Project
	}
	var ev journal.Event
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	if thread, ok := st.GetThread(authThreadID); ok && thread.ScheduledJobID != "" {
		if s.scheduler == nil {
			return nil, policy.ErrNotFound
		}
		seq, checkErr := s.scheduler.AgendaApproval(tc, authThreadID, authTurnID, reqID)
		if checkErr != nil {
			return nil, checkErr
		}
		ev, err = s.journal.AppendAtSeq(tc.UserID, seq, journal.BatchEvent{Kind: journal.EventTurnPermissionDecided, WorkspaceID: authWorkspaceID, ThreadID: authThreadID, TurnID: authTurnID, ActorID: tc.Username, Payload: decision})
	} else {
		ev, err = s.journal.Append(tc, journal.EventTurnPermissionDecided, authWorkspaceID, authThreadID, authTurnID, tc.Username, decision)
	}
	if err != nil {
		return nil, err
	}
	committed = true
	resolved := s.policy.CommitApproval(resv, p.OptionID)
	return map[string]any{"resolved": resolved, "seq": ev.Seq}, nil
}
