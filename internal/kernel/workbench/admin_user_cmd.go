package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) adminUserCreate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		Username      string   `json:"username"`
		DisplayName   string   `json:"displayName"`
		Password      string   `json:"password"`
		Role          string   `json:"role"`
		AllowedAgents []string `json:"allowedAgents"`
		AllowedModels []string `json:"allowedModels"`
		QuotaLimit2h  float64  `json:"quotaLimit2h"`
		QuotaLimitDay float64  `json:"quotaLimitDay"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	username, err := validateIdent(p.Username)
	if err != nil || len(p.Password) < 6 {
		return nil, fmt.Errorf("%w: 用户名仅限字母数字._-且密码至少 6 位", policy.ErrInvalidInput)
	}
	if p.Role == "" {
		p.Role = tenant.RoleUser
	}
	if p.Role != tenant.RoleUser && p.Role != tenant.RoleAdmin {
		return nil, fmt.Errorf("%w: invalid role", policy.ErrInvalidInput)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(p.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	u := &store.UserRecord{
		Username:      username,
		PasswordHash:  string(hash),
		DisplayName:   strings.TrimSpace(p.DisplayName),
		Role:          p.Role,
		WorkspaceRoot: filepath.Join(s.cfg.WorkspaceBaseDir, username),
		SkillsRoot:    filepath.Join(s.cfg.DataDir, "skills", username),
		AllowedAgents: p.AllowedAgents,
		AllowedModels: p.AllowedModels,
		QuotaLimit2h:  p.QuotaLimit2h,
		QuotaLimitDay: p.QuotaLimitDay,
	}
	if u.DisplayName == "" {
		u.DisplayName = u.Username
	}
	if err := s.control.CreateUser(u); err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	if s.shares != nil && !u.Disabled {
		s.shares.SetUserActive(u.ID, true)
	}
	_ = os.MkdirAll(u.WorkspaceRoot, 0o755)
	_ = os.MkdirAll(u.SkillsRoot, 0o755)
	return map[string]any{"user": u}, nil
}

func (s *Service) adminUserDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID int64 `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || p.ID <= 0 {
		return nil, fmt.Errorf("%w: invalid user id", policy.ErrInvalidInput)
	}
	if p.ID == tc.UserID {
		return nil, fmt.Errorf("%w: 不能删除自己的账号", tenant.ErrForbidden)
	}
	target, err := s.control.GetUserByID(p.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, policy.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if target.Role != tenant.RoleUser {
		return nil, fmt.Errorf("%w: 只能删除普通成员", tenant.ErrForbidden)
	}
	var affected []share.RevokedPair
	if s.shares != nil {
		affected = s.shares.SnapshotAffectedByUser(p.ID)
	}
	contactPeers, _ := s.control.ListAcceptedContacts(p.ID)
	pendingTargets, _ := s.control.ListOutgoingPendingContactTargets(p.ID)
	if err := s.control.DeleteMember(p.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, policy.ErrNotFound
		}
		return nil, err
	}
	if s.shares != nil {
		_ = s.shares.Reload()
	}
	if s.actor != nil {
		s.actor.CancelAllRunsByUser(p.ID)
	}
	if s.shareNotifier != nil {
		s.shareNotifier.RevokeMemberAccess(p.ID, affected)
		s.notifyContactsOfUserUnavailable(p.ID, tc.UserID, contactPeers, pendingTargets)
	}
	return map[string]any{"ok": true, "id": p.ID}, nil
}

func (s *Service) adminUserUpdate(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID            int64     `json:"id"`
		DisplayName   *string   `json:"displayName"`
		Password      *string   `json:"password"`
		Role          *string   `json:"role"`
		Disabled      *bool     `json:"disabled"`
		AllowedAgents *[]string `json:"allowedAgents"`
		AllowedModels *[]string `json:"allowedModels"`
		QuotaLimit2h  *float64  `json:"quotaLimit2h"`
		QuotaLimitDay *float64  `json:"quotaLimitDay"`
	}
	if err := decodePayload(raw, &p); err != nil || p.ID <= 0 {
		return nil, fmt.Errorf("%w: invalid user payload", policy.ErrInvalidInput)
	}
	var patch store.UserPatch
	if p.Password != nil {
		pw := *p.Password
		if len(pw) < 6 {
			return nil, fmt.Errorf("%w: 密码至少 6 位", policy.ErrInvalidInput)
		}
		if len([]byte(pw)) > 72 {
			return nil, fmt.Errorf("%w: 密码长度不能超过 72 字节", policy.ErrInvalidInput)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		h := string(hash)
		patch.PasswordHash = &h
	}
	if p.DisplayName != nil {
		dn := strings.TrimSpace(*p.DisplayName)
		patch.DisplayName = &dn
	}
	if p.Role != nil {
		if *p.Role != tenant.RoleUser && *p.Role != tenant.RoleAdmin {
			return nil, fmt.Errorf("%w: invalid role", policy.ErrInvalidInput)
		}
		role := *p.Role
		patch.Role = &role
	}
	if p.Disabled != nil {
		disabled := *p.Disabled
		patch.Disabled = &disabled
	}
	if p.QuotaLimit2h != nil {
		q := *p.QuotaLimit2h
		patch.QuotaLimit2h = &q
	}
	if p.QuotaLimitDay != nil {
		q := *p.QuotaLimitDay
		patch.QuotaLimitDay = &q
	}
	if p.AllowedAgents != nil {
		ag := append([]string(nil), (*p.AllowedAgents)...)
		patch.AllowedAgents = &ag
	}
	if p.AllowedModels != nil {
		md := append([]string(nil), (*p.AllowedModels)...)
		patch.AllowedModels = &md
	}
	if p.ID != tc.UserID && (patch.PasswordHash != nil || (patch.Disabled != nil && *patch.Disabled)) {
		patch.RevokeTokens = true
	}

	prevUser, _ := s.control.GetUserByID(p.ID)
	wasActive := prevUser == nil || !prevUser.Disabled
	var affected []share.RevokedPair
	var contactPeers []*store.UserRecord
	var pendingTargets []int64
	if patch.Disabled != nil && *patch.Disabled && wasActive {
		if s.shares != nil {
			affected = s.shares.SnapshotAffectedByUser(p.ID)
		}
		contactPeers, _ = s.control.ListAcceptedContacts(p.ID)
		pendingTargets, _ = s.control.ListOutgoingPendingContactTargets(p.ID)
	}

	updated, err := s.control.PatchUser(p.ID, patch)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: user not found", policy.ErrNotFound)
		}
		return nil, err
	}
	if patch.Disabled != nil {
		if *patch.Disabled {
			if s.shares != nil {
				s.shares.SetUserActive(p.ID, false)
			}
			if s.actor != nil {
				s.actor.CancelAllRunsByUser(p.ID)
			}
			if s.shareNotifier != nil {
				s.shareNotifier.RevokeMemberAccess(p.ID, affected)
				s.notifyContactsOfUserUnavailable(p.ID, tc.UserID, contactPeers, pendingTargets)
			}
		} else if s.shares != nil {
			s.shares.SetUserActive(p.ID, true)
		}
	}
	// If an admin is demoted to non-admin, immediately revoke any shared host-path workspaces
	// that are no longer shareable under non-admin containment rules.
	if prevUser != nil && prevUser.Role == tenant.RoleAdmin && updated.Role != tenant.RoleAdmin && !updated.Disabled {
		s.revokeUnshareableWorkspacesAfterDemotion(updated)
	}
	return map[string]any{"user": updated}, nil
}

func (s *Service) notifyContactsOfUserUnavailable(userID, actorUserID int64, contactPeers []*store.UserRecord, pendingTargets []int64) {
	if s.shareNotifier == nil || userID <= 0 {
		return
	}
	if len(contactPeers) > 0 {
		peerIDs := make([]int64, 0, len(contactPeers))
		for _, peer := range contactPeers {
			if peer != nil && peer.ID > 0 && peer.ID != userID {
				peerIDs = append(peerIDs, peer.ID)
			}
		}
		if len(peerIDs) > 0 {
			s.shareNotifier.NotifyContactControl(peerIDs, share.ContactControlEvent{
				Kind:            journal.EventContactRemoved,
				UserID:          userID,
				RemovedByUserID: actorUserID,
			})
		}
	}
	if len(pendingTargets) > 0 {
		s.shareNotifier.NotifyContactControl(pendingTargets, share.ContactControlEvent{
			Kind:   journal.EventContactRejected,
			UserID: userID,
		})
	}
}

func (s *Service) revokeUnshareableWorkspacesAfterDemotion(owner *store.UserRecord) {
	if owner == nil || s.control == nil {
		return
	}
	wsShares, err := s.control.ListWorkspaceSharesByOwner(owner.ID)
	if err != nil || len(wsShares) == 0 {
		return
	}
	ownerTC, _, err := s.tenantContextForUserID(owner.ID)
	if err != nil {
		return
	}
	st, err := s.proj.StateFor(owner.ID)
	if err != nil {
		return
	}
	checked := map[string]bool{}
	for _, rec := range wsShares {
		if rec == nil || checked[rec.WorkspaceID] {
			continue
		}
		checked[rec.WorkspaceID] = true
		wsView, ok := st.GetWorkspace(rec.WorkspaceID)
		if ok {
			if _, canShare, _ := share.CanShareWorkspace(ownerTC, wsView); canShare {
				continue
			}
		}
		_ = s.control.DeleteWorkspaceSharesByWorkspace(owner.ID, rec.WorkspaceID)
		var affectedUIDs []int64
		if s.shares != nil {
			affectedUIDs = s.shares.DeleteWorkspace(owner.ID, rec.WorkspaceID)
		}
		for _, uid := range affectedUIDs {
			if s.shareNotifier != nil {
				s.shareNotifier.RevokeWorkspaceAccess(owner.ID, rec.WorkspaceID, uid)
			}
			s.cancelRevokedWorkspaceTurns(owner.ID, rec.WorkspaceID, uid)
		}
		if s.shareNotifier != nil && len(affectedUIDs) > 0 {
			title := rec.WorkspaceID
			if wsView != nil && wsView.Name != "" {
				title = wsView.Name
			}
			recipients := append(append([]int64(nil), affectedUIDs...), owner.ID)
			s.shareNotifier.NotifyShareControl(recipients, share.ControlEvent{
				Kind:          journal.EventShareRevoked,
				TargetType:    store.ShareTargetWorkspace,
				TargetID:      rec.WorkspaceID,
				OwnerUserID:   owner.ID,
				OwnerUsername: owner.Username,
				OwnerName:     share.DisplayName(owner),
				Title:         title,
				SharedWith:    []share.ParticipantView{},
			})
		}
	}
}

func (s *Service) userAgentDefaultsSet(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p struct {
		AgentID       string  `json:"agentId"`
		DefaultModel  *string `json:"defaultModel"`
		DefaultEffort *string `json:"defaultEffort"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	agentID := strings.TrimSpace(p.AgentID)
	if agentID == "" {
		return nil, fmt.Errorf("%w: agentId required", policy.ErrInvalidInput)
	}
	if p.DefaultModel == nil && p.DefaultEffort == nil {
		return nil, fmt.Errorf("%w: defaultModel or defaultEffort required", policy.ErrInvalidInput)
	}
	if !tc.AllowsAgent(agentID) {
		return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, agentID)
	}
	ag, err := s.control.GetAgent(agentID)
	if err != nil || !ag.Enabled || (ag.AdminOnly && !tc.IsAdmin()) {
		return nil, fmt.Errorf("%w: agent not found", policy.ErrNotFound)
	}
	var modelPtr, effortPtr *string
	if p.DefaultModel != nil {
		m := strings.TrimSpace(*p.DefaultModel)
		if len(m) > 256 {
			return nil, fmt.Errorf("%w: defaultModel too long", policy.ErrInvalidInput)
		}
		if m != "" && !tc.AllowsModel(m) {
			return nil, fmt.Errorf("%w: %s", policy.ErrModelDenied, m)
		}
		modelPtr = &m
	}
	if p.DefaultEffort != nil {
		e := strings.TrimSpace(*p.DefaultEffort)
		if len(e) > 64 {
			return nil, fmt.Errorf("%w: defaultEffort too long", policy.ErrInvalidInput)
		}
		effortPtr = &e
	}
	pref, err := s.control.SetUserAgentDefault(tc.UserID, ag.ID, modelPtr, effortPtr)
	if err != nil {
		return nil, err
	}
	effModel, effEffort := store.ResolveAgentDefaults(ag, pref)
	if effModel != "" && !tc.AllowsModel(effModel) {
		effModel = ""
	}
	return map[string]any{
		"ok":            true,
		"agentId":       ag.ID,
		"defaultModel":  effModel,
		"defaultEffort": effEffort,
	}, nil
}
