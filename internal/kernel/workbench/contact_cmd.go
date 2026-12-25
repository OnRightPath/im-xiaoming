package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	contactRequestRateLimit  = 10
	contactRequestRateWindow = 10 * time.Minute
	contactRejectCooldown    = 24 * time.Hour
	contactMaxNoteRunes      = 120
)

func (s *Service) allowContactRequest(userID int64, now time.Time) bool {
	s.contactReqMu.Lock()
	defer s.contactReqMu.Unlock()
	if s.contactReqHits == nil {
		s.contactReqHits = make(map[int64][]time.Time)
	}
	cutoff := now.Add(-contactRequestRateWindow)
	hits := s.contactReqHits[userID]
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= contactRequestRateLimit {
		s.contactReqHits[userID] = kept
		return false
	}
	s.contactReqHits[userID] = append(kept, now)
	return true
}

func (s *Service) listContactViews(userID int64) []share.ContactView {
	out := []share.ContactView{}
	if s.control == nil || userID <= 0 {
		return out
	}
	users, err := s.control.ListAcceptedContacts(userID)
	if err != nil {
		return out
	}
	for _, u := range users {
		if u == nil || u.ID == userID || u.Disabled {
			continue
		}
		out = append(out, share.ContactViewFromUser(u))
	}
	return out
}

func (s *Service) listIncomingContactRequestViews(userID int64) []share.ContactRequestView {
	out := []share.ContactRequestView{}
	if s.control == nil || userID <= 0 {
		return out
	}
	recs, err := s.control.ListIncomingContactRequests(userID)
	if err != nil {
		return out
	}
	for _, rec := range recs {
		out = append(out, share.ContactRequestViewFromRecord(rec))
	}
	return out
}

func contactViewFromTenantContext(tc *tenant.Context) share.ContactView {
	if tc == nil {
		return share.ContactView{}
	}
	return share.ContactView{
		ID:          tc.UserID,
		Username:    tc.Username,
		DisplayName: share.ContextDisplayName(tc),
		Role:        tc.Role,
	}
}

func (s *Service) contactViewForUser(userID int64, fallbackTC *tenant.Context) share.ContactView {
	if s.control != nil && userID > 0 {
		if u, err := s.control.GetUserByID(userID); err == nil && u != nil {
			return share.ContactViewFromUser(u)
		}
	}
	if fallbackTC != nil && fallbackTC.UserID == userID {
		return contactViewFromTenantContext(fallbackTC)
	}
	return share.ContactView{ID: userID}
}

func (s *Service) contactRequest(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		Username string `json:"username"`
		Note     string `json:"note"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	username := strings.TrimSpace(p.Username)
	username = strings.TrimLeft(username, "@＠")
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("%w: 请输入对方用户名", policy.ErrInvalidInput)
	}
	if username == tc.Username {
		return nil, fmt.Errorf("%w: 不能添加自己为联系人", policy.ErrInvalidInput)
	}
	if !s.allowContactRequest(tc.UserID, time.Now().UTC()) {
		return nil, fmt.Errorf("%w: 添加联系人操作过于频繁，请稍后再试", policy.ErrRateLimited)
	}

	note := strings.TrimSpace(p.Note)
	if runes := []rune(note); len(runes) > contactMaxNoteRunes {
		note = string(runes[:contactMaxNoteRunes])
	}

	target, err := s.control.GetUserByUsername(username)
	if errors.Is(err, store.ErrNotFound) || target == nil || target.Disabled {
		// Anti-enumeration: never disclose whether an unknown or disabled username exists.
		return map[string]any{"ok": true, "submitted": true}, nil
	}
	if err != nil {
		return nil, err
	}
	if target.ID == tc.UserID {
		return nil, fmt.Errorf("%w: 不能添加自己为联系人", policy.ErrInvalidInput)
	}

	outcome, reqRec, err := s.control.UpsertContactRequest(tc.UserID, target.ID, note, contactRejectCooldown)
	if err != nil {
		return nil, err
	}

	switch outcome {
	case store.ContactOutcomeAlreadyContact:
		cv := share.ContactViewFromUser(target)
		return map[string]any{
			"ok":             true,
			"alreadyContact": true,
			"contact":        cv,
		}, nil

	case store.ContactOutcomeAutoAccepted:
		targetView := share.ContactViewFromUser(target)
		selfView := s.contactViewForUser(tc.UserID, tc)
		if s.shareNotifier != nil {
			s.shareNotifier.NotifyContactControl([]int64{tc.UserID}, share.ContactControlEvent{
				Kind:             journal.EventContactAccepted,
				Contact:          &targetView,
				AcceptedByUserID: tc.UserID,
			})
			s.shareNotifier.NotifyContactControl([]int64{target.ID}, share.ContactControlEvent{
				Kind:             journal.EventContactAccepted,
				Contact:          &selfView,
				AcceptedByUserID: tc.UserID,
			})
		}
		return map[string]any{
			"ok":           true,
			"autoAccepted": true,
			"contact":      targetView,
		}, nil

	case store.ContactOutcomePending:
		if s.shareNotifier != nil && reqRec != nil {
			reqView := share.ContactRequestViewFromRecord(*reqRec)
			s.shareNotifier.NotifyContactControl([]int64{target.ID}, share.ContactControlEvent{
				Kind:    journal.EventContactRequested,
				Request: &reqView,
			})
		}
		return map[string]any{"ok": true, "submitted": true}, nil

	default:
		// already_pending or cooldown: silent neutral response, no WS push.
		return map[string]any{"ok": true, "submitted": true}, nil
	}
}

func (s *Service) contactAccept(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		UserID int64 `json:"userId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if p.UserID <= 0 || p.UserID == tc.UserID {
		return nil, fmt.Errorf("%w: invalid contact userId", policy.ErrInvalidInput)
	}
	accepted, err := s.control.AcceptContactRequest(tc.UserID, p.UserID)
	if err != nil {
		return nil, err
	}
	if !accepted {
		return nil, fmt.Errorf("%w: contact request not found", policy.ErrNotFound)
	}

	peerView := s.contactViewForUser(p.UserID, nil)
	selfView := s.contactViewForUser(tc.UserID, tc)
	if s.shareNotifier != nil {
		s.shareNotifier.NotifyContactControl([]int64{tc.UserID}, share.ContactControlEvent{
			Kind:             journal.EventContactAccepted,
			Contact:          &peerView,
			AcceptedByUserID: tc.UserID,
		})
		s.shareNotifier.NotifyContactControl([]int64{p.UserID}, share.ContactControlEvent{
			Kind:             journal.EventContactAccepted,
			Contact:          &selfView,
			AcceptedByUserID: tc.UserID,
		})
	}

	return map[string]any{
		"ok":               true,
		"contact":          peerView,
		"contacts":         s.listContactViews(tc.UserID),
		"incomingRequests": s.listIncomingContactRequestViews(tc.UserID),
	}, nil
}

func (s *Service) contactReject(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		UserID int64 `json:"userId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if p.UserID <= 0 || p.UserID == tc.UserID {
		return nil, fmt.Errorf("%w: invalid contact userId", policy.ErrInvalidInput)
	}
	rejected, err := s.control.RejectContactRequest(tc.UserID, p.UserID)
	if err != nil {
		return nil, err
	}
	if !rejected {
		return nil, fmt.Errorf("%w: contact request not found", policy.ErrNotFound)
	}

	// Notify ONLY the rejecter's own sessions (NEVER notify the requester).
	if s.shareNotifier != nil {
		s.shareNotifier.NotifyContactControl([]int64{tc.UserID}, share.ContactControlEvent{
			Kind:   journal.EventContactRejected,
			UserID: p.UserID,
		})
	}

	return map[string]any{
		"ok":               true,
		"incomingRequests": s.listIncomingContactRequestViews(tc.UserID),
	}, nil
}

func (s *Service) contactRemove(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		UserID int64 `json:"userId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	if p.UserID <= 0 || p.UserID == tc.UserID {
		return nil, fmt.Errorf("%w: invalid contact userId", policy.ErrInvalidInput)
	}

	s.shareGateMu.Lock()
	removed, err := s.control.RemoveContact(tc.UserID, p.UserID)
	if err != nil {
		s.shareGateMu.Unlock()
		return nil, err
	}
	if !removed {
		s.shareGateMu.Unlock()
		return nil, fmt.Errorf("%w: contact not found", policy.ErrNotFound)
	}
	thRevs, wsRevs, err := s.control.DeleteSharesBetweenUsers(tc.UserID, p.UserID)
	if err != nil {
		s.shareGateMu.Unlock()
		return nil, err
	}
	if s.shares != nil {
		for _, r := range thRevs {
			s.shares.DeleteThreadShare(r.OwnerUserID, r.ThreadID, r.TargetUserID)
		}
		for _, r := range wsRevs {
			s.shares.DeleteWorkspaceShare(r.OwnerUserID, r.WorkspaceID, r.TargetUserID)
		}
	}
	s.shareGateMu.Unlock()

	// Synchronously close PTYs and cancel active runs / evict idle ACP sessions in BOTH directions.
	if s.shareNotifier != nil {
		for _, r := range wsRevs {
			s.shareNotifier.RevokeWorkspaceAccess(r.OwnerUserID, r.WorkspaceID, r.TargetUserID)
		}
		s.shareNotifier.RevokeWorkspaceAccess(tc.UserID, "", p.UserID)
		s.shareNotifier.RevokeWorkspaceAccess(p.UserID, "", tc.UserID)
	}
	if s.actor != nil {
		s.actor.CancelSharedUserRuns(tc.UserID, "", p.UserID)
		s.actor.CancelSharedUserRuns(p.UserID, "", tc.UserID)
	}

	if s.shareNotifier != nil {
		users := s.activeUsersMap()
		ownerMeta := func(ownerID int64) (username, name string) {
			if u := users[ownerID]; u != nil {
				return u.Username, share.DisplayName(u)
			}
			if u, err := s.control.GetUserByID(ownerID); err == nil && u != nil {
				return u.Username, share.DisplayName(u)
			}
			return "", ""
		}
		ownerStates := map[int64]*projection.TenantState{}
		stateOf := func(ownerID int64) *projection.TenantState {
			if st, ok := ownerStates[ownerID]; ok {
				return st
			}
			if s.proj != nil {
				if st, err := s.proj.StateFor(ownerID); err == nil {
					ownerStates[ownerID] = st
					return st
				}
			}
			return nil
		}

		for _, r := range wsRevs {
			uname, dname := ownerMeta(r.OwnerUserID)
			title := r.WorkspaceID
			if st := stateOf(r.OwnerUserID); st != nil {
				if ws, ok := st.GetWorkspace(r.WorkspaceID); ok && ws.Name != "" {
					title = ws.Name
				}
			}
			s.shareNotifier.NotifyShareControl([]int64{r.TargetUserID, r.OwnerUserID}, share.ControlEvent{
				Kind:          journal.EventShareRevoked,
				TargetType:    store.ShareTargetWorkspace,
				TargetID:      r.WorkspaceID,
				OwnerUserID:   r.OwnerUserID,
				OwnerUsername: uname,
				OwnerName:     dname,
				Title:         title,
				SharedWith:    s.buildWorkspaceSharedWith(r.OwnerUserID, r.WorkspaceID, users),
			})
		}

		for _, r := range thRevs {
			uname, dname := ownerMeta(r.OwnerUserID)
			title := r.ThreadID
			sharedWith := []share.ParticipantView{}
			if st := stateOf(r.OwnerUserID); st != nil {
				if th, ok := st.GetThread(r.ThreadID); ok {
					if th.Title != "" {
						title = th.Title
					}
					sharedWith = s.buildThreadSharedWith(r.OwnerUserID, th, users)
				}
			}
			s.shareNotifier.NotifyShareControl([]int64{r.TargetUserID, r.OwnerUserID}, share.ControlEvent{
				Kind:          journal.EventShareRevoked,
				TargetType:    store.ShareTargetThread,
				TargetID:      r.ThreadID,
				OwnerUserID:   r.OwnerUserID,
				OwnerUsername: uname,
				OwnerName:     dname,
				Title:         title,
				SharedWith:    sharedWith,
			})
		}

		s.shareNotifier.NotifyContactControl([]int64{tc.UserID}, share.ContactControlEvent{
			Kind:            journal.EventContactRemoved,
			UserID:          p.UserID,
			RemovedByUserID: tc.UserID,
		})
		s.shareNotifier.NotifyContactControl([]int64{p.UserID}, share.ContactControlEvent{
			Kind:            journal.EventContactRemoved,
			UserID:          tc.UserID,
			RemovedByUserID: tc.UserID,
		})
	}

	return map[string]any{
		"ok":           true,
		"contacts":     s.listContactViews(tc.UserID),
		"revokedCount": len(thRevs) + len(wsRevs),
	}, nil
}
