package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

const (
	maxCrossTenantForkTurns = 500
	maxCrossTenantForkBytes = 32 * 1024 * 1024
)

func (s *Service) SetShareControl(idx *share.Index, notifier share.Notifier) {
	s.shares = idx
	s.shareNotifier = notifier
}

func (s *Service) tenantContextForUserID(userID int64) (*tenant.Context, *store.UserRecord, error) {
	if s.control == nil || userID <= 0 {
		return nil, nil, tenant.ErrUnauthenticated
	}
	u, err := s.control.GetUserByID(userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, policy.ErrNotFound
		}
		return nil, nil, err
	}
	if u.Disabled {
		return nil, nil, tenant.ErrForbidden
	}
	tc := &tenant.Context{
		UserID:        u.ID,
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          u.Role,
		WorkspaceRoot: u.WorkspaceRoot,
		SkillsRoot:    u.SkillsRoot,
		RuntimeRoot:   filepath.Join(s.cfg.DataDir, "runtime", u.Username),
		AllowedAgents: append([]string(nil), u.AllowedAgents...),
		AllowedModels: append([]string(nil), u.AllowedModels...),
		QuotaLimit2h:  u.QuotaLimit2h,
		QuotaLimitDay: u.QuotaLimitDay,
	}
	return tc, u, nil
}

// ResolveWorkspaceDirForOwner authorizes and resolves (ownerUserID, workspaceID) for actorTC.
// For own workspaces it delegates to ResolveWorkspaceDir. For cross-tenant workspaces it enforces
// workspace_shares permission AND re-validates CanShareWorkspace at runtime, returning a scoped
// tenant.Context pinned strictly to the owner's authorized directory.
func (s *Service) ResolveWorkspaceDirForOwner(ownerUserID int64, actorTC *tenant.Context, workspaceID string, requireWrite bool) (string, *tenant.Context, error) {
	if actorTC == nil {
		return "", nil, tenant.ErrUnauthenticated
	}
	if ownerUserID == 0 || ownerUserID == actorTC.UserID {
		dir, err := s.ResolveWorkspaceDir(actorTC, workspaceID)
		return dir, actorTC, err
	}
	if s.shares == nil {
		return "", nil, tenant.ErrForbidden
	}
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return "", nil, tenant.ErrForbidden
	}
	wsPerm := s.shares.WorkspacePermission(ownerUserID, wsID, actorTC.UserID)
	if wsPerm == "" {
		return "", nil, tenant.ErrForbidden
	}
	if requireWrite && wsPerm != store.SharePermissionCollaborate {
		return "", nil, tenant.ErrForbidden
	}
	ownerTC, _, err := s.tenantContextForUserID(ownerUserID)
	if err != nil {
		return "", nil, tenant.ErrForbidden
	}
	ownerSt, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return "", nil, err
	}
	wsView, ok := ownerSt.GetWorkspace(wsID)
	if !ok {
		return "", nil, fmt.Errorf("%w: workspace %q not found", policy.ErrNotFound, wsID)
	}
	safeOwnerDir, canShare, _ := share.CanShareWorkspace(ownerTC, wsView)
	if !canShare {
		return "", nil, tenant.ErrForbidden
	}
	readOnly := wsPerm != store.SharePermissionCollaborate
	return safeOwnerDir, actorTC.WithSharedWorkspace(safeOwnerDir, readOnly), nil
}

func (s *Service) authorizeThreadAccess(ownerUserID int64, actorTC *tenant.Context, threadID string, requireCollaborate bool) (*projection.ThreadView, string, error) {
	if actorTC == nil {
		return nil, "", tenant.ErrUnauthenticated
	}
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return nil, "", fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return nil, "", err
	}
	th, ok := st.GetThread(tid)
	if !ok || th.ScheduledJobID != "" {
		return nil, "", fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}
	if ownerUserID == actorTC.UserID {
		return th, "owner", nil
	}
	if s.shares == nil {
		return nil, "", tenant.ErrForbidden
	}
	perm, source := s.shares.ThreadPermission(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq, actorTC.UserID)
	if source == store.ShareTargetWorkspace && th.WorkspaceID != "" {
		ownerTC, _, err := s.tenantContextForUserID(ownerUserID)
		wsView, wsOK := st.GetWorkspace(th.WorkspaceID)
		if err != nil || !wsOK {
			perm = s.shares.DirectThreadPermission(ownerUserID, th.ID, actorTC.UserID)
		} else if _, canShare, _ := share.CanShareWorkspace(ownerTC, wsView); !canShare {
			perm = s.shares.DirectThreadPermission(ownerUserID, th.ID, actorTC.UserID)
		}
	}
	if perm == "" || (requireCollaborate && perm != store.SharePermissionCollaborate) {
		return nil, "", tenant.ErrForbidden
	}
	return th, perm, nil
}

func (s *Service) activeUsersMap() map[int64]*store.UserRecord {
	out := map[int64]*store.UserRecord{}
	if s.control == nil {
		return out
	}
	users, err := s.control.ListActiveUsers()
	if err != nil {
		return out
	}
	for _, u := range users {
		out[u.ID] = u
	}
	return out
}

func (s *Service) buildThreadSharedWith(ownerUserID int64, th *projection.ThreadView, users map[int64]*store.UserRecord) []share.ParticipantView {
	if s.shares == nil || th == nil {
		return []share.ParticipantView{}
	}
	directMap := map[int64]*store.ThreadShareRecord{}
	for _, rec := range s.shares.DirectThreadShares(ownerUserID, th.ID) {
		directMap[rec.TargetUserID] = rec
	}
	recipients := s.shares.RecipientsForThread(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq)
	out := make([]share.ParticipantView, 0, len(recipients))
	for _, r := range recipients {
		u := users[r.UserID]
		if u == nil {
			continue
		}
		_, hasDirect := directMap[r.UserID]
		out = append(out, share.ParticipantView{
			UserID:       u.ID,
			Username:     u.Username,
			DisplayName:  share.DisplayName(u),
			Permission:   r.Permission,
			ViaWorkspace: !hasDirect,
		})
	}
	return out
}

func (s *Service) buildWorkspaceSharedWith(ownerUserID int64, wsID string, users map[int64]*store.UserRecord) []share.ParticipantView {
	if s.shares == nil || wsID == "" {
		return []share.ParticipantView{}
	}
	recs := s.shares.DirectWorkspaceShares(ownerUserID, wsID)
	out := make([]share.ParticipantView, 0, len(recs))
	for _, rec := range recs {
		u := users[rec.TargetUserID]
		if u == nil {
			continue
		}
		out = append(out, share.ParticipantView{
			UserID:                 u.ID,
			Username:               u.Username,
			DisplayName:            share.DisplayName(u),
			Permission:             rec.Permission,
			IncludeExistingThreads: rec.IncludeExistingThreads,
		})
	}
	return out
}

func sanitizeSharedWorkspacePayload(ws *projection.WorkspaceView, owner *store.UserRecord, recipientIsAdmin bool, perm string, sharedWith []share.ParticipantView, summary *share.SummaryView) map[string]any {
	pathVal := ""
	if recipientIsAdmin {
		pathVal = ws.Path
	}
	m := map[string]any{
		"id":              ws.ID,
		"name":            ws.Name,
		"path":            pathVal,
		"archived":        ws.Archived,
		"createdAt":       ws.CreatedAt,
		"ownerUserId":     owner.ID,
		"ownerUsername":   owner.Username,
		"ownerName":       share.DisplayName(owner),
		"sharePermission": perm,
		"isShared":        true,
		"canShare":        false,
		"sharedWith":      sharedWith,
	}
	if summary != nil {
		m["summary"] = summary
	}
	return m
}

func (s *Service) triggerShareSummaryAsync(ownerTC *tenant.Context, targetType, targetID string, sourceSeq uint64, safeWorkspaceDir string) {
	if s.control == nil || s.actor == nil || ownerTC == nil {
		return
	}
	sfKey := fmt.Sprintf("%d:%s:%s", ownerTC.UserID, targetType, targetID)
	s.summaryMu.Lock()
	if s.summaryStopped {
		s.summaryMu.Unlock()
		return
	}
	if s.summaryInFlight == nil {
		s.summaryInFlight = make(map[string]bool)
	}
	if s.summaryInFlight[sfKey] {
		s.summaryMu.Unlock()
		return
	}
	s.summaryInFlight[sfKey] = true
	s.summaryWG.Add(1)
	stopCh := s.summaryStop
	s.summaryMu.Unlock()

	ownerCopy := *ownerTC
	go func() {
		defer s.summaryWG.Done()
		defer func() {
			s.summaryMu.Lock()
			delete(s.summaryInFlight, sfKey)
			s.summaryMu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if stopCh != nil {
			go func() {
				select {
				case <-stopCh:
					cancel()
				case <-ctx.Done():
				}
			}()
		}

		// For workspace summary, gather ONLY already-visible shared thread titles (never unshared private threads).
		var visibleTitles []string
		if targetType == store.ShareTargetWorkspace {
			visibleTitles = s.visibleSharedThreadTitlesForWorkspace(ownerCopy.UserID, targetID)
		}

		sumText, highlights, _ := s.actor.GenerateShareSummary(ctx, &ownerCopy, targetType, targetID, visibleTitles, safeWorkspaceDir)
		committed, rec, err := s.control.CommitGeneratedShareSummary(ownerCopy.UserID, targetType, targetID, sourceSeq, store.ShareSummaryStatusReady, sumText, highlights)
		if err != nil || !committed || rec == nil {
			return
		}
		s.broadcastSummaryUpdated(ownerCopy.UserID, targetType, targetID, share.SummaryViewFromRecord(rec))
	}()
}

// visibleSharedThreadTitlesForWorkspace returns titles ONLY for non-scheduled threads in wsID
// that are currently visible to at least one active family recipient.
// When include_existing_threads == false, older private threads are strictly excluded.
func (s *Service) visibleSharedThreadTitlesForWorkspace(ownerUserID int64, wsID string) []string {
	if s.shares == nil {
		return nil
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return nil
	}
	boot := st.Bootstrap()
	var titles []string
	for _, th := range boot.Threads {
		if th == nil || th.WorkspaceID != wsID || th.ScheduledJobID != "" {
			continue
		}
		if s.shares.IsThreadActivelyShared(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq) {
			if t := strings.TrimSpace(th.Title); t != "" {
				titles = append(titles, t)
			}
		}
	}
	return titles
}

func (s *Service) broadcastSummaryUpdated(ownerUserID int64, targetType, targetID string, summary *share.SummaryView) {
	if s.shareNotifier == nil || summary == nil {
		return
	}
	_, ownerRec, err := s.tenantContextForUserID(ownerUserID)
	if err != nil {
		return
	}
	recipients := []int64{ownerUserID}
	title := targetID
	if st, stErr := s.proj.StateFor(ownerUserID); stErr == nil {
		if targetType == store.ShareTargetThread {
			if th, ok := st.GetThread(targetID); ok {
				title = th.Title
				if s.shares != nil {
					for _, r := range s.shares.RecipientsForThread(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq) {
						recipients = append(recipients, r.UserID)
					}
				}
			}
		} else if targetType == store.ShareTargetWorkspace {
			if ws, ok := st.GetWorkspace(targetID); ok {
				title = ws.Name
			}
			if s.shares != nil {
				for _, r := range s.shares.RecipientsForWorkspace(ownerUserID, targetID) {
					recipients = append(recipients, r.UserID)
				}
			}
		}
	}
	s.shareNotifier.NotifyShareControl(recipients, share.ControlEvent{
		Kind:          journal.EventShareSummaryUpdated,
		TargetType:    targetType,
		TargetID:      targetID,
		OwnerUserID:   ownerUserID,
		OwnerUsername: ownerRec.Username,
		OwnerName:     share.DisplayName(ownerRec),
		Title:         title,
		Summary:       summary,
	})
}

func (s *Service) shareThreadUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID         string `json:"threadId"`
		TargetUserID     int64  `json:"targetUserId"`
		Permission       string `json:"permission"`
		IncludeWorkspace bool   `json:"includeWorkspace"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(p.ThreadID)
	perm := strings.ToLower(strings.TrimSpace(p.Permission))
	if tid == "" || p.TargetUserID <= 0 || p.TargetUserID == tc.UserID || (perm != store.SharePermissionView && perm != store.SharePermissionCollaborate) {
		return nil, fmt.Errorf("%w: invalid share.thread.upsert payload", policy.ErrInvalidInput)
	}
	areContacts, err := s.control.AreContacts(tc.UserID, p.TargetUserID)
	if err != nil {
		return nil, err
	}
	if !areContacts {
		return nil, fmt.Errorf("%w: 请先添加对方为联系人并等待同意后再共享", tenant.ErrForbidden)
	}
	targetUser, err := s.control.GetUserByID(p.TargetUserID)
	if err != nil || targetUser == nil || targetUser.Disabled {
		return nil, fmt.Errorf("%w: target user not found", policy.ErrNotFound)
	}
	ownerRec, err := s.control.GetUserByID(tc.UserID)
	if err != nil {
		return nil, err
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	th, ok := st.GetThread(tid)
	if !ok || th.ScheduledJobID != "" {
		return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}

	wsName := ""
	var wsView *projection.WorkspaceView
	if th.WorkspaceID != "" {
		if w, exists := st.GetWorkspace(th.WorkspaceID); exists {
			wsView = w
			wsName = w.Name
		}
	}

	var prevEffPerm string
	if s.shares != nil {
		prevEffPerm, _ = s.shares.ThreadPermission(tc.UserID, th.ID, th.WorkspaceID, th.CreatedSeq, p.TargetUserID)
	}

	var safeDir string
	if p.IncludeWorkspace {
		var canShare bool
		var reason string
		safeDir, canShare, reason = share.CanShareWorkspace(tc, wsView)
		if !canShare {
			return nil, fmt.Errorf("%w: %s", policy.ErrInvalidInput, reason)
		}
	}

	latestSeq, _ := s.journal.LatestSeq(tc.UserID)
	workspaceShared := false
	var wsCreated bool
	var wsRec *store.WorkspaceShareRecord
	var wsSumView *share.SummaryView
	var shouldGenWS bool

	s.shareGateMu.RLock()
	stillContacts, err := s.control.AreContacts(tc.UserID, p.TargetUserID)
	if err != nil {
		s.shareGateMu.RUnlock()
		return nil, err
	}
	if !stillContacts {
		s.shareGateMu.RUnlock()
		return nil, fmt.Errorf("%w: 请先添加对方为联系人并等待同意后再共享", tenant.ErrForbidden)
	}
	if p.IncludeWorkspace {
		includeExisting := false
		wsPerm := perm
		if existingWS, err := s.control.GetWorkspaceShare(tc.UserID, wsView.ID, p.TargetUserID); err == nil && existingWS != nil {
			includeExisting = existingWS.IncludeExistingThreads
			wsPerm = share.MaxPermission(existingWS.Permission, perm)
		}
		wsCreated, wsRec, err = s.control.UpsertWorkspaceShare(tc.UserID, wsView.ID, p.TargetUserID, wsPerm, includeExisting, latestSeq)
		if err != nil {
			s.shareGateMu.RUnlock()
			return nil, err
		}
		if s.shares != nil {
			s.shares.UpsertWorkspaceShare(wsRec)
		}
		workspaceShared = true
	} else if s.shares != nil && th.WorkspaceID != "" {
		workspaceShared = s.shares.WorkspacePermission(tc.UserID, th.WorkspaceID, p.TargetUserID) != ""
	}

	_, rec, err := s.control.UpsertThreadShare(tc.UserID, th.ID, p.TargetUserID, perm)
	if err != nil {
		s.shareGateMu.RUnlock()
		return nil, err
	}
	if s.shares != nil {
		s.shares.UpsertThreadShare(rec)
	}
	s.shareGateMu.RUnlock()

	if p.IncludeWorkspace && wsRec != nil {
		var wsSumRec *store.ShareSummaryRecord
		shouldGenWS, wsSumRec, _ = s.control.BeginShareSummaryGeneration(tc.UserID, store.ShareTargetWorkspace, wsView.ID, latestSeq, false)
		wsSumView = share.SummaryViewFromRecord(wsSumRec)
		if s.shareNotifier != nil {
			users := s.activeUsersMap()
			wsSharedWith := s.buildWorkspaceSharedWith(tc.UserID, wsView.ID, users)
			kind := journal.EventShareUpdated
			if wsCreated {
				kind = journal.EventShareGranted
			}
			inc := wsRec.IncludeExistingThreads
			s.shareNotifier.NotifyShareControl([]int64{p.TargetUserID, tc.UserID}, share.ControlEvent{
				Kind:                   kind,
				TargetType:             store.ShareTargetWorkspace,
				TargetID:               wsView.ID,
				OwnerUserID:            tc.UserID,
				OwnerUsername:          ownerRec.Username,
				OwnerName:              share.DisplayName(ownerRec),
				Title:                  wsView.Name,
				Permission:             wsRec.Permission,
				IncludeExistingThreads: &inc,
				SharedWith:             wsSharedWith,
				Workspace:              sanitizeSharedWorkspacePayload(wsView, ownerRec, targetUser.Role == tenant.RoleAdmin, wsRec.Permission, wsSharedWith, wsSumView),
				Summary:                wsSumView,
			})
		}
		if shouldGenWS {
			s.triggerShareSummaryAsync(tc, store.ShareTargetWorkspace, wsView.ID, latestSeq, safeDir)
		}
	}

	effPerm := perm
	effSource := store.ShareTargetThread
	if s.shares != nil {
		if ep, es := s.shares.ThreadPermission(tc.UserID, th.ID, th.WorkspaceID, th.CreatedSeq, p.TargetUserID); ep != "" {
			effPerm, effSource = ep, es
		}
	}

	// If effective permission downgraded from collaborate to view, cancel target's active turns.
	if prevEffPerm == store.SharePermissionCollaborate && effPerm != store.SharePermissionCollaborate && s.actor != nil {
		s.actor.CancelSharedUserRuns(tc.UserID, th.ID, p.TargetUserID)
	}

	shouldGen, sumRec, _ := s.control.BeginShareSummaryGeneration(tc.UserID, store.ShareTargetThread, th.ID, latestSeq, false)
	sumView := share.SummaryViewFromRecord(sumRec)

	users := s.activeUsersMap()
	sharedWith := s.buildThreadSharedWith(tc.UserID, th, users)

	if s.shareNotifier != nil {
		kind := journal.EventShareUpdated
		if prevEffPerm == "" {
			kind = journal.EventShareGranted
		}
		s.shareNotifier.NotifyShareControl([]int64{p.TargetUserID, tc.UserID}, share.ControlEvent{
			Kind:          kind,
			TargetType:    store.ShareTargetThread,
			TargetID:      th.ID,
			OwnerUserID:   tc.UserID,
			OwnerUsername: ownerRec.Username,
			OwnerName:     share.DisplayName(ownerRec),
			Title:         th.Title,
			Permission:    effPerm,
			SharedWith:    sharedWith,
			Thread:        share.ThreadPayload(th, ownerRec, wsName, effPerm, effSource, sharedWith, sumView),
			Summary:       sumView,
		})
	}
	if shouldGen {
		s.triggerShareSummaryAsync(tc, store.ShareTargetThread, th.ID, latestSeq, "")
	}

	return map[string]any{
		"ok":              true,
		"sharedWith":      sharedWith,
		"summary":         sumView,
		"workspaceShared": workspaceShared,
	}, nil
}

func (s *Service) shareThreadRevoke(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		ThreadID     string `json:"threadId"`
		TargetUserID int64  `json:"targetUserId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(p.ThreadID)
	if tid == "" || p.TargetUserID <= 0 {
		return nil, fmt.Errorf("%w: invalid share.thread.revoke payload", policy.ErrInvalidInput)
	}
	ownerRec, err := s.control.GetUserByID(tc.UserID)
	if err != nil {
		return nil, err
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	th, ok := st.GetThread(tid)
	if !ok {
		return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
	}

	if _, err := s.control.DeleteThreadShare(tc.UserID, tid, p.TargetUserID); err != nil {
		return nil, err
	}
	if s.shares != nil {
		s.shares.DeleteThreadShare(tc.UserID, tid, p.TargetUserID)
	}

	remPerm, remSource := "", ""
	if s.shares != nil {
		remPerm, remSource = s.shares.ThreadPermission(tc.UserID, th.ID, th.WorkspaceID, th.CreatedSeq, p.TargetUserID)
	}
	stillViaWorkspace := remPerm != ""

	if !stillViaWorkspace || remPerm != store.SharePermissionCollaborate {
		if s.actor != nil {
			s.actor.CancelSharedUserRuns(tc.UserID, tid, p.TargetUserID)
		}
		if s.shareNotifier != nil {
			s.shareNotifier.RevokeThreadAccess(tc.UserID, tid, p.TargetUserID)
		}
	}

	users := s.activeUsersMap()
	sharedWith := s.buildThreadSharedWith(tc.UserID, th, users)

	if s.shareNotifier != nil {
		if !stillViaWorkspace {
			s.shareNotifier.NotifyShareControl([]int64{p.TargetUserID, tc.UserID}, share.ControlEvent{
				Kind:          journal.EventShareRevoked,
				TargetType:    store.ShareTargetThread,
				TargetID:      th.ID,
				OwnerUserID:   tc.UserID,
				OwnerUsername: ownerRec.Username,
				OwnerName:     share.DisplayName(ownerRec),
				Title:         th.Title,
				SharedWith:    sharedWith,
			})
		} else {
			wsName := ""
			if w, exists := st.GetWorkspace(th.WorkspaceID); exists {
				wsName = w.Name
			}
			var sumView *share.SummaryView
			if sr, err := s.control.GetShareSummary(tc.UserID, store.ShareTargetThread, th.ID); err == nil {
				sumView = share.SummaryViewFromRecord(sr)
			}
			s.shareNotifier.NotifyShareControl([]int64{p.TargetUserID, tc.UserID}, share.ControlEvent{
				Kind:          journal.EventShareUpdated,
				TargetType:    store.ShareTargetThread,
				TargetID:      th.ID,
				OwnerUserID:   tc.UserID,
				OwnerUsername: ownerRec.Username,
				OwnerName:     share.DisplayName(ownerRec),
				Title:         th.Title,
				Permission:    remPerm,
				SharedWith:    sharedWith,
				Thread:        share.ThreadPayload(th, ownerRec, wsName, remPerm, remSource, sharedWith, sumView),
				Summary:       sumView,
			})
		}
	}

	return map[string]any{
		"ok":                true,
		"sharedWith":        sharedWith,
		"stillViaWorkspace": stillViaWorkspace,
	}, nil
}

func (s *Service) shareWorkspaceUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID            string `json:"workspaceId"`
		TargetUserID           int64  `json:"targetUserId"`
		Permission             string `json:"permission"`
		IncludeExistingThreads bool   `json:"includeExistingThreads"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	wsID := strings.TrimSpace(p.WorkspaceID)
	perm := strings.ToLower(strings.TrimSpace(p.Permission))
	if wsID == "" || p.TargetUserID <= 0 || p.TargetUserID == tc.UserID || (perm != store.SharePermissionView && perm != store.SharePermissionCollaborate) {
		return nil, fmt.Errorf("%w: invalid share.workspace.upsert payload", policy.ErrInvalidInput)
	}
	areContacts, err := s.control.AreContacts(tc.UserID, p.TargetUserID)
	if err != nil {
		return nil, err
	}
	if !areContacts {
		return nil, fmt.Errorf("%w: 请先添加对方为联系人并等待同意后再共享", tenant.ErrForbidden)
	}
	targetUser, err := s.control.GetUserByID(p.TargetUserID)
	if err != nil || targetUser == nil || targetUser.Disabled {
		return nil, fmt.Errorf("%w: target user not found", policy.ErrNotFound)
	}
	ownerRec, err := s.control.GetUserByID(tc.UserID)
	if err != nil {
		return nil, err
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	wsView, ok := st.GetWorkspace(wsID)
	if !ok {
		return nil, fmt.Errorf("%w: workspace not found", policy.ErrNotFound)
	}
	safeDir, canShare, reason := share.CanShareWorkspace(tc, wsView)
	if !canShare {
		return nil, fmt.Errorf("%w: %s", policy.ErrInvalidInput, reason)
	}

	prevPerm := ""
	prevIncludeExisting := false
	if existing, err := s.control.GetWorkspaceShare(tc.UserID, wsID, p.TargetUserID); err == nil && existing != nil {
		prevPerm = existing.Permission
		prevIncludeExisting = existing.IncludeExistingThreads
	} else if s.shares != nil {
		prevPerm = s.shares.WorkspacePermission(tc.UserID, wsID, p.TargetUserID)
	}
	latestSeq, _ := s.journal.LatestSeq(tc.UserID)

	s.shareGateMu.RLock()
	stillContacts, err := s.control.AreContacts(tc.UserID, p.TargetUserID)
	if err != nil {
		s.shareGateMu.RUnlock()
		return nil, err
	}
	if !stillContacts {
		s.shareGateMu.RUnlock()
		return nil, fmt.Errorf("%w: 请先添加对方为联系人并等待同意后再共享", tenant.ErrForbidden)
	}
	created, rec, err := s.control.UpsertWorkspaceShare(tc.UserID, wsID, p.TargetUserID, perm, p.IncludeExistingThreads, latestSeq)
	if err != nil {
		s.shareGateMu.RUnlock()
		return nil, err
	}
	if s.shares != nil {
		s.shares.UpsertWorkspaceShare(rec)
	}
	s.shareGateMu.RUnlock()

	// If downgraded from collaborate -> view, immediately close PTYs and cancel active runs/idle ACP
	// where collaborate was lost. If includeExistingThreads flipped true -> false, also cancel active
	// runs & evict idle ACP on historical threads that are no longer collaborative.
	if prevPerm == store.SharePermissionCollaborate && perm != store.SharePermissionCollaborate {
		if s.shareNotifier != nil {
			s.shareNotifier.RevokeWorkspaceAccess(tc.UserID, wsID, p.TargetUserID)
		}
		s.cancelRevokedWorkspaceTurns(tc.UserID, wsID, p.TargetUserID)
	} else if prevIncludeExisting && !p.IncludeExistingThreads {
		s.cancelRevokedWorkspaceTurns(tc.UserID, wsID, p.TargetUserID)
	}

	shouldGen, sumRec, _ := s.control.BeginShareSummaryGeneration(tc.UserID, store.ShareTargetWorkspace, wsID, latestSeq, false)
	sumView := share.SummaryViewFromRecord(sumRec)

	users := s.activeUsersMap()
	sharedWith := s.buildWorkspaceSharedWith(tc.UserID, wsID, users)

	if s.shareNotifier != nil {
		kind := journal.EventShareUpdated
		if created {
			kind = journal.EventShareGranted
		}
		inc := rec.IncludeExistingThreads
		s.shareNotifier.NotifyShareControl([]int64{p.TargetUserID, tc.UserID}, share.ControlEvent{
			Kind:                   kind,
			TargetType:             store.ShareTargetWorkspace,
			TargetID:               wsID,
			OwnerUserID:            tc.UserID,
			OwnerUsername:          ownerRec.Username,
			OwnerName:              share.DisplayName(ownerRec),
			Title:                  wsView.Name,
			Permission:             rec.Permission,
			IncludeExistingThreads: &inc,
			SharedWith:             sharedWith,
			Workspace:              sanitizeSharedWorkspacePayload(wsView, ownerRec, targetUser.Role == tenant.RoleAdmin, rec.Permission, sharedWith, sumView),
			Summary:                sumView,
		})
	}
	if shouldGen {
		s.triggerShareSummaryAsync(tc, store.ShareTargetWorkspace, wsID, latestSeq, safeDir)
	}

	return map[string]any{
		"ok":         true,
		"sharedWith": sharedWith,
		"summary":    sumView,
	}, nil
}

func (s *Service) shareWorkspaceRevoke(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		WorkspaceID  string `json:"workspaceId"`
		TargetUserID int64  `json:"targetUserId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	wsID := strings.TrimSpace(p.WorkspaceID)
	if wsID == "" || p.TargetUserID <= 0 {
		return nil, fmt.Errorf("%w: invalid share.workspace.revoke payload", policy.ErrInvalidInput)
	}
	ownerRec, err := s.control.GetUserByID(tc.UserID)
	if err != nil {
		return nil, err
	}
	wsTitle := wsID
	if st, err := s.proj.StateFor(tc.UserID); err == nil {
		if ws, ok := st.GetWorkspace(wsID); ok {
			wsTitle = ws.Name
		}
	}

	if _, err := s.control.DeleteWorkspaceShare(tc.UserID, wsID, p.TargetUserID); err != nil {
		return nil, err
	}
	if s.shares != nil {
		s.shares.DeleteWorkspaceShare(tc.UserID, wsID, p.TargetUserID)
	}

	if s.shareNotifier != nil {
		s.shareNotifier.RevokeWorkspaceAccess(tc.UserID, wsID, p.TargetUserID)
	}
	s.cancelRevokedWorkspaceTurns(tc.UserID, wsID, p.TargetUserID)

	users := s.activeUsersMap()
	sharedWith := s.buildWorkspaceSharedWith(tc.UserID, wsID, users)

	if s.shareNotifier != nil {
		s.shareNotifier.NotifyShareControl([]int64{p.TargetUserID, tc.UserID}, share.ControlEvent{
			Kind:          journal.EventShareRevoked,
			TargetType:    store.ShareTargetWorkspace,
			TargetID:      wsID,
			OwnerUserID:   tc.UserID,
			OwnerUsername: ownerRec.Username,
			OwnerName:     share.DisplayName(ownerRec),
			Title:         wsTitle,
			SharedWith:    sharedWith,
		})
	}

	return map[string]any{
		"ok":         true,
		"sharedWith": sharedWith,
	}, nil
}

func (s *Service) cancelRevokedWorkspaceTurns(ownerUserID int64, wsID string, targetUserID int64) {
	if s.actor == nil {
		return
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return
	}
	for _, th := range st.Bootstrap().Threads {
		if th == nil || th.WorkspaceID != wsID {
			continue
		}
		if s.shares != nil {
			if perm, _ := s.shares.ThreadPermission(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq, targetUserID); perm == store.SharePermissionCollaborate {
				continue
			}
		}
		s.actor.CancelSharedUserRuns(ownerUserID, th.ID, targetUserID)
	}
}

func filterNativeTurns(turns []*projection.TurnView) []*projection.TurnView {
	var out []*projection.TurnView
	for round, targets := range projection.DialogueRounds(turns) {
		if targets.Native() {
			out = append(out, round...)
		}
	}
	return out
}

func usableForkWorkspace(tc *tenant.Context, ws *projection.WorkspaceView) bool {
	if ws == nil || ws.Archived || strings.TrimSpace(ws.Path) == "" {
		return false
	}
	dir, err := tc.ResolveWorkspacePath(ws.Path)
	return err == nil && !workspace.IsDisallowedSnapshotRoot(dir)
}

// Never publish a private copy through an implicit destination with existing recipients.
func (s *Service) privateForkWorkspace(tc *tenant.Context, st *projection.TenantState) string {
	var root, fallback string
	for _, ws := range st.Bootstrap().Workspaces {
		if !usableForkWorkspace(tc, ws) || (s.shares != nil && len(s.shares.DirectWorkspaceShares(tc.UserID, ws.ID)) > 0) {
			continue
		}
		if ws.ID == "ws-default" {
			return ws.ID
		}
		if root == "" && filepath.Clean(ws.Path) == filepath.Clean(tc.WorkspaceRoot) {
			root = ws.ID
		}
		if fallback == "" {
			fallback = ws.ID
		}
	}
	if root != "" {
		return root
	}
	return fallback
}

// shareThreadFork materializes a self-contained copy of a shared (or own) thread into
// the caller's own journal & workspace. Survives share revocation and owner thread deletion.
func (s *Service) shareThreadFork(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		OwnerUserID       int64  `json:"ownerUserId"`
		ThreadID          string `json:"threadId"`
		TargetWorkspaceID string `json:"targetWorkspaceId"`
		UpToTurnID        string `json:"upToTurnId"`
		Title             string `json:"title"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	srcID := strings.TrimSpace(p.ThreadID)
	if srcID == "" {
		return nil, fmt.Errorf("%w: threadId required", policy.ErrInvalidInput)
	}
	ownerID := p.OwnerUserID
	if ownerID <= 0 {
		ownerID = tc.UserID
	}

	// Authorize read access (view or collaborate for cross-tenant, or owner).
	src, _, err := s.authorizeThreadAccess(ownerID, tc, srcID, false)
	if err != nil {
		return nil, err
	}

	ownerSt, err := s.proj.StateFor(ownerID)
	if err != nil {
		return nil, err
	}
	var ownerPaths []string
	if ownerWS, ok := ownerSt.GetWorkspace(src.WorkspaceID); ok && ownerWS.Path != "" {
		ownerPaths = append(ownerPaths, ownerWS.Path)
	}
	if ownerRec, uErr := s.control.GetUserByID(ownerID); uErr == nil && ownerRec != nil && ownerRec.WorkspaceRoot != "" {
		ownerPaths = append(ownerPaths, ownerRec.WorkspaceRoot)
	}

	// Validate target workspace strictly in recipient's own projection (default ws-default).
	targetSt, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	targetWSID := strings.TrimSpace(p.TargetWorkspaceID)
	needDefaultWS := false
	if targetWSID != "" {
		ws, ok := targetSt.GetWorkspace(targetWSID)
		if !ok {
			return nil, fmt.Errorf("%w: target workspace %q not found", policy.ErrNotFound, targetWSID)
		}
		if !usableForkWorkspace(tc, ws) {
			return nil, fmt.Errorf("%w: 请选择未归档的个人项目目录", policy.ErrInvalidInput)
		}
	} else {
		targetWSID = s.privateForkWorkspace(tc, targetSt)
		if targetWSID == "" {
			if !usableForkWorkspace(tc, &projection.WorkspaceView{Path: tc.WorkspaceRoot}) {
				return nil, fmt.Errorf("%w: 请先创建可用的个人工作区", policy.ErrInvalidInput)
			}
			targetWSID = "ws-default"
			if _, exists := targetSt.GetWorkspace(targetWSID); exists {
				targetWSID = uuid.NewString()
			}
			needDefaultWS = true
		}
	}

	// Read full timeline from ownerState and filter out isolated rounds.
	page, err := ownerSt.ReadTimeline(ctx, srcID, projection.TimelineOptions{Slim: false})
	if err != nil {
		return nil, err
	}
	turns := page.Turns
	upTo := strings.TrimSpace(p.UpToTurnID)
	if upTo != "" {
		foundIdx := -1
		for i, t := range turns {
			if t != nil && t.ID == upTo {
				foundIdx = i
				break
			}
		}
		if foundIdx < 0 {
			return nil, fmt.Errorf("%w: turn %q not found", policy.ErrNotFound, upTo)
		}
		turns = turns[:foundIdx+1]
	}
	turns = filterNativeTurns(turns)
	if len(turns) > maxCrossTenantForkTurns {
		return nil, fmt.Errorf("%w: 对话过长，请选择较早的消息复制", policy.ErrInvalidInput)
	}

	for _, turn := range turns {
		if turn.Status == "streaming" {
			return nil, fmt.Errorf("%w: 回复仍在生成，请等待完成或从已完成的消息复制", policy.ErrInvalidInput)
		}
	}

	// Re-validate agent, model, and group members against recipient tc (reject isolated/disallowed).
	isCallableNonIsolated := func(agentID string) *store.AgentRecord {
		if agentID == "" || s.control == nil {
			return nil
		}
		ag, err := s.control.GetAgent(agentID)
		if err != nil || ag == nil || !ag.Enabled || ag.IsIsolated() {
			return nil
		}
		if !tc.AllowsAgent(ag.ID) || (ag.AdminOnly && !tc.IsAdmin()) {
			return nil
		}
		return ag
	}
	firstCallable := func() *store.AgentRecord {
		if s.control == nil {
			return nil
		}
		if list, err := s.control.ListAgents(); err == nil {
			for _, ag := range list {
				if ag != nil && ag.Enabled && !ag.IsIsolated() && tc.AllowsAgent(ag.ID) && (!ag.AdminOnly || tc.IsAdmin()) {
					return ag
				}
			}
		}
		return nil
	}

	selectedAgent := isCallableNonIsolated(src.AgentID)
	if selectedAgent == nil {
		selectedAgent = firstCallable()
	}
	newAgentID := ""
	newModel := ""
	newEffort := src.ThinkingEffort
	if selectedAgent != nil {
		newAgentID = selectedAgent.ID
		var userDef *store.UserAgentDefault
		if pref, err := s.control.GetUserAgentDefault(tc.UserID, selectedAgent.ID); err == nil {
			userDef = pref
		}
		defModel, defEffort := store.ResolveAgentDefaults(selectedAgent, userDef)
		if src.AgentID == selectedAgent.ID && src.Model != "" && tc.AllowsModel(src.Model) {
			newModel = src.Model
		} else if defModel != "" && tc.AllowsModel(defModel) {
			newModel = defModel
		}
		if newEffort == "" {
			newEffort = defEffort
		}
	}
	if newEffort == "" {
		newEffort = "medium"
	}

	newKind := src.Kind
	var newGroupMembers []string
	newGroupHost := ""
	newGroupMode := ""
	if src.Kind == "group" {
		for _, mid := range src.GroupMembers {
			if isCallableNonIsolated(mid) != nil {
				newGroupMembers = append(newGroupMembers, mid)
			}
		}
		if len(newGroupMembers) > 0 {
			newGroupMode = src.GroupMode
			if isCallableNonIsolated(src.GroupHostID) != nil {
				newGroupHost = src.GroupHostID
			} else {
				newGroupHost = newGroupMembers[0]
			}
		} else {
			newKind = "direct"
		}
	}

	title := strings.TrimSpace(p.Title)
	if title == "" {
		base := strings.TrimSuffix(strings.TrimSpace(src.Title), " · 副本")
		if ownerID != tc.UserID {
			base = share.RedactText(base, ownerPaths...)
		}
		if base == "" {
			base = "共享对话"
		}
		title = base + " · 副本"
	}

	now := time.Now().UTC()
	newThreadID := uuid.NewString()
	newTV := projection.ThreadView{
		ID:                newThreadID,
		WorkspaceID:       targetWSID,
		Title:             title,
		Kind:              newKind,
		AgentID:           newAgentID,
		Model:             newModel,
		ThinkingEffort:    newEffort,
		PermissionProfile: sandbox.Automatic,
		AutoApprove:       true,
		GroupMode:         newGroupMode,
		GroupHostID:       newGroupHost,
		GroupMembers:      newGroupMembers,
		CreatedByUserID:   tc.UserID,
		ACPSessions:       map[string]string{},
		Queue:             []projection.QueueItem{},
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	batch := make([]journal.BatchEvent, 0, 2+len(turns)*3)
	if needDefaultWS {
		if err := os.MkdirAll(tc.WorkspaceRoot, 0o755); err != nil {
			return nil, err
		}
		batch = append(batch, journal.BatchEvent{
			Kind:        journal.EventWorkspaceRegistered,
			WorkspaceID: targetWSID,
			ActorID:     "system",
			Timestamp:   now,
			Payload: map[string]any{
				"id":   targetWSID,
				"name": "个人工作区",
				"path": tc.WorkspaceRoot,
			},
		})
	}
	batch = append(batch, journal.BatchEvent{
		Kind:        journal.EventThreadCreated,
		WorkspaceID: targetWSID,
		ThreadID:    newThreadID,
		ActorID:     tc.Username,
		Timestamp:   now,
		Payload:     newTV,
	})

	copiedTurns := 0
	totalBytes := 0
	for _, srcTurn := range turns {
		if srcTurn == nil {
			continue
		}
		content := srcTurn.Content
		if ownerID != tc.UserID {
			content = share.RedactText(content, ownerPaths...)
		}
		if totalBytes+len(content) > maxCrossTenantForkBytes {
			return nil, fmt.Errorf("%w: 对话过大，请选择较早的消息复制", policy.ErrInvalidInput)
		}
		totalBytes += len(content)

		newTurnID := uuid.NewString()

		if srcTurn.Role == "user" {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnUserMessage,
				WorkspaceID: targetWSID,
				ThreadID:    newThreadID,
				TurnID:      newTurnID,
				ActorID:     srcTurn.ActorID,
				Timestamp:   now,
				Payload: projection.UserMessage{
					Content:         content,
					AwaitingStart:   false,
					IsolatedTargets: []string{},
					SenderUserID:    srcTurn.SenderUserID,
					SenderUsername:  srcTurn.SenderUsername,
					SenderName:      srcTurn.SenderName,
					HumanOnly:       srcTurn.HumanOnly,
				},
			})
			copiedTurns++
			continue
		}

		// Assistant turn: preserve full text (including whiteboards) and compact ToolView (HasDetails=false, zero raw I/O).
		actorID := srcTurn.ActorID
		if actorID == "" {
			actorID = newAgentID
		}
		batch = append(batch, journal.BatchEvent{
			Kind:        journal.EventTurnStarted,
			WorkspaceID: targetWSID,
			ThreadID:    newThreadID,
			TurnID:      newTurnID,
			ActorID:     actorID,
			Timestamp:   now,
			Payload: map[string]any{
				"actorName":         srcTurn.ActorName,
				"model":             srcTurn.Model,
				"triggeredByUserId": srcTurn.TriggeredByUserID,
				"triggeredByName":   srcTurn.TriggeredByName,
			},
		})
		for _, tool := range srcTurn.Tools {
			toolTitle := tool.Title
			if ownerID != tc.UserID {
				toolTitle = share.ToolSummary(tool).Title
			}
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnToolEvent,
				WorkspaceID: targetWSID,
				ThreadID:    newThreadID,
				TurnID:      newTurnID,
				ActorID:     actorID,
				Timestamp:   now,
				Payload: projection.ToolEvent{
					ToolCallID:       tool.ToolCallID,
					ParentToolCallID: tool.ParentToolCallID,
					Title:            toolTitle,
					Kind:             tool.Kind,
					Status:           tool.Status,
					HasDetails:       false,
				},
			})
		}
		if content != "" {
			batch = append(batch, journal.BatchEvent{
				Kind:        journal.EventTurnTextDelta,
				WorkspaceID: targetWSID,
				ThreadID:    newThreadID,
				TurnID:      newTurnID,
				ActorID:     actorID,
				Timestamp:   now,
				Payload:     journal.TextDelta{Text: content},
			})
		}
		status := srcTurn.Status
		if status == "" {
			status = "done"
		}
		batch = append(batch, journal.BatchEvent{
			Kind:        journal.EventTurnCompleted,
			WorkspaceID: targetWSID,
			ThreadID:    newThreadID,
			TurnID:      newTurnID,
			ActorID:     actorID,
			Timestamp:   now,
			Payload: map[string]any{
				"status": status,
			},
		})
		copiedTurns++
	}

	// Permission may have been revoked while the source history was read.
	if _, _, err := s.authorizeThreadAccess(ownerID, tc, srcID, false); err != nil {
		return nil, err
	}
	evs, err := s.journal.AppendBatchForUser(tc.UserID, batch)
	if err != nil {
		return nil, err
	}
	var lastSeq uint64
	if len(evs) > 0 {
		for _, ev := range evs {
			if ev.Kind == journal.EventThreadCreated && ev.ThreadID == newThreadID {
				newTV.CreatedSeq = ev.Seq
				break
			}
		}
		lastSeq = evs[len(evs)-1].Seq
	}
	return map[string]any{
		"thread":      newTV,
		"copiedTurns": copiedTurns,
		"seq":         lastSeq,
	}, nil
}

func (s *Service) shareSummaryUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		TargetType string   `json:"targetType"`
		TargetID   string   `json:"targetId"`
		Summary    string   `json:"summary"`
		Highlights []string `json:"highlights"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	targetType := strings.ToLower(strings.TrimSpace(p.TargetType))
	targetID := strings.TrimSpace(p.TargetID)
	summaryText := strings.TrimSpace(p.Summary)
	if (targetType != store.ShareTargetThread && targetType != store.ShareTargetWorkspace) || targetID == "" || summaryText == "" {
		return nil, fmt.Errorf("%w: targetType, targetId, and summary required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	if targetType == store.ShareTargetThread {
		if th, ok := st.GetThread(targetID); !ok || th.ScheduledJobID != "" {
			return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
		}
	} else {
		if _, ok := st.GetWorkspace(targetID); !ok {
			return nil, fmt.Errorf("%w: workspace not found", policy.ErrNotFound)
		}
	}
	var cleanHighlights []string
	for _, h := range p.Highlights {
		if t := strings.TrimSpace(h); t != "" {
			cleanHighlights = append(cleanHighlights, t)
			if len(cleanHighlights) >= 6 {
				break
			}
		}
	}
	latestSeq, _ := s.journal.LatestSeq(tc.UserID)
	rec, err := s.control.UpdateShareSummaryByUser(tc.UserID, targetType, targetID, latestSeq, summaryText, cleanHighlights)
	if err != nil {
		return nil, err
	}
	sumView := share.SummaryViewFromRecord(rec)
	s.broadcastSummaryUpdated(tc.UserID, targetType, targetID, sumView)
	return map[string]any{"ok": true, "summary": sumView}, nil
}

func (s *Service) shareSummaryRegenerate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		TargetType string `json:"targetType"`
		TargetID   string `json:"targetId"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	targetType := strings.ToLower(strings.TrimSpace(p.TargetType))
	targetID := strings.TrimSpace(p.TargetID)
	if (targetType != store.ShareTargetThread && targetType != store.ShareTargetWorkspace) || targetID == "" {
		return nil, fmt.Errorf("%w: targetType and targetId required", policy.ErrInvalidInput)
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, err
	}
	safeDir := ""
	if targetType == store.ShareTargetThread {
		if th, ok := st.GetThread(targetID); !ok || th.ScheduledJobID != "" {
			return nil, fmt.Errorf("%w: thread not found", policy.ErrNotFound)
		}
	} else {
		ws, ok := st.GetWorkspace(targetID)
		if !ok {
			return nil, fmt.Errorf("%w: workspace not found", policy.ErrNotFound)
		}
		if d, ok, _ := share.CanShareWorkspace(tc, ws); ok {
			safeDir = d
		}
	}

	latestSeq, _ := s.journal.LatestSeq(tc.UserID)
	_, rec, err := s.control.BeginShareSummaryGeneration(tc.UserID, targetType, targetID, latestSeq, true)
	if err != nil {
		return nil, err
	}
	sumView := share.SummaryViewFromRecord(rec)
	s.broadcastSummaryUpdated(tc.UserID, targetType, targetID, sumView)
	s.triggerShareSummaryAsync(tc, targetType, targetID, latestSeq, safeDir)
	return map[string]any{"ok": true, "summary": sumView}, nil
}
