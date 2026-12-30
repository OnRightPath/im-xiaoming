package share

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

// SummaryView is the canonical JSON DTO for thread/workspace share summaries.
type SummaryView struct {
	Status       string   `json:"status"`
	Summary      string   `json:"summary"`
	Highlights   []string `json:"highlights"`
	SourceSeq    uint64   `json:"sourceSeq"`
	EditedByUser bool     `json:"editedByUser"`
	GeneratedAt  string   `json:"generatedAt,omitempty"`
	UpdatedAt    string   `json:"updatedAt,omitempty"`
}

func SummaryViewFromRecord(rec *store.ShareSummaryRecord) *SummaryView {
	if rec == nil {
		return nil
	}
	hl := append([]string(nil), rec.Highlights...)
	if hl == nil {
		hl = []string{}
	}
	v := &SummaryView{
		Status:       rec.Status,
		Summary:      rec.Summary,
		Highlights:   hl,
		SourceSeq:    rec.SourceSeq,
		EditedByUser: rec.EditedByUser,
	}
	if rec.GeneratedAt != nil && !rec.GeneratedAt.IsZero() {
		v.GeneratedAt = rec.GeneratedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	if !rec.UpdatedAt.IsZero() {
		v.UpdatedAt = rec.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	return v
}

// FamilyMember is the public non-admin family member directory entry.
type FamilyMember struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
}

// ContactView is the canonical JSON DTO for an accepted contact (identical to FamilyMember).
type ContactView = FamilyMember

func ContactViewFromUser(u *store.UserRecord) ContactView {
	if u == nil {
		return ContactView{}
	}
	return ContactView{
		ID:          u.ID,
		Username:    u.Username,
		DisplayName: DisplayName(u),
		Role:        u.Role,
	}
}

// ContactRequestView is the canonical JSON DTO for a pending incoming contact request.
type ContactRequestView struct {
	UserID      int64  `json:"userId"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Note        string `json:"note"`
	CreatedAt   string `json:"createdAt"`
}

func ContactRequestViewFromRecord(rec store.ContactRequestRecord) ContactRequestView {
	dn := strings.TrimSpace(rec.DisplayName)
	if dn == "" {
		dn = rec.Username
	}
	created := ""
	if !rec.CreatedAt.IsZero() {
		created = rec.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	return ContactRequestView{
		UserID:      rec.UserID,
		Username:    rec.Username,
		DisplayName: dn,
		Note:        rec.Note,
		CreatedAt:   created,
	}
}

// ContactControlEvent is pushed via ShareHub as a seq:0 WebSocket contact control frame.
type ContactControlEvent struct {
	Kind             journal.EventKind
	Request          *ContactRequestView
	Contact          *ContactView
	UserID           int64
	AcceptedByUserID int64
	RemovedByUserID  int64
}

// ParticipantView describes a member who has access to a shared thread or workspace.
type ParticipantView struct {
	UserID                 int64  `json:"userId"`
	Username               string `json:"username"`
	DisplayName            string `json:"displayName"`
	Permission             string `json:"permission"`
	ViaWorkspace           bool   `json:"viaWorkspace,omitempty"`
	IncludeExistingThreads bool   `json:"includeExistingThreads,omitempty"`
}

// RecipientAccess describes an active recipient's effective access to a shared entity.
type RecipientAccess struct {
	UserID     int64
	Permission string // "view" | "collaborate"
	Source     string // "thread" | "workspace"
}

// RevokedPair captures a share relation broken by revocation or member removal/disable.
type RevokedPair struct {
	OwnerUserID  int64
	TargetUserID int64
	TargetType   string // "thread" | "workspace"
	TargetID     string
}

// ControlEvent is pushed via ShareHub as a seq:0 WebSocket control frame.
type ControlEvent struct {
	Kind                   journal.EventKind
	TargetType             string
	TargetID               string
	OwnerUserID            int64
	OwnerUsername          string
	OwnerName              string
	Title                  string
	Permission             string
	IncludeExistingThreads *bool
	SharedWith             []ParticipantView
	Thread                 any
	Workspace              any
	Summary                *SummaryView
}

// Notifier bridges domain share mutations to transport WS/PTY/turn revocation hooks.
type Notifier interface {
	NotifyShareControl(recipientIDs []int64, ev ControlEvent)
	NotifyContactControl(recipientIDs []int64, ev ContactControlEvent)
	RevokeWorkspaceAccess(ownerUserID int64, workspaceID string, targetUserID int64)
	RevokeThreadAccess(ownerUserID int64, threadID string, targetUserID int64)
	RevokeMemberAccess(userID int64, affected []RevokedPair)
}

func DisplayName(u *store.UserRecord) string {
	if u == nil {
		return ""
	}
	if strings.TrimSpace(u.DisplayName) != "" {
		return strings.TrimSpace(u.DisplayName)
	}
	return u.Username
}

func ContextDisplayName(tc *tenant.Context) string {
	if tc == nil {
		return ""
	}
	if strings.TrimSpace(tc.DisplayName) != "" {
		return strings.TrimSpace(tc.DisplayName)
	}
	return tc.Username
}

func MaxPermission(a, b string) string {
	if a == store.SharePermissionCollaborate || b == store.SharePermissionCollaborate {
		return store.SharePermissionCollaborate
	}
	if a == store.SharePermissionView || b == store.SharePermissionView {
		return store.SharePermissionView
	}
	return ""
}

// CanShareWorkspace enforces the ws-default, WorkspaceRoot, host-path, and system-root guards.
// It is called both on share creation and at every runtime cross-tenant workspace access.
func CanShareWorkspace(ownerTC *tenant.Context, ws *projection.WorkspaceView) (safePath string, ok bool, reason string) {
	if ownerTC == nil || ws == nil {
		return "", false, "工作区不存在"
	}
	if ws.ID == "ws-default" {
		return "", false, "默认工作区不支持共享"
	}
	rawPath := strings.TrimSpace(ws.Path)
	if rawPath == "" {
		return "", false, "工作区路径无效"
	}

	var err error
	if ownerTC.IsAdmin() {
		// Create a clean unscoped copy to resolve owner's own workspace path.
		unscoped := *ownerTC
		unscoped.ScopedWorkspaceRoot = ""
		unscoped.ScopedWorkspaceReadOnly = false
		safePath, err = unscoped.ResolveWorkspacePath(rawPath)
		if err != nil {
			return "", false, "工作区路径无效"
		}
	} else {
		if strings.TrimSpace(ownerTC.WorkspaceRoot) == "" {
			return "", false, "仅管理员可共享宿主机目录"
		}
		safePath, err = tenant.ResolveInside(ownerTC.WorkspaceRoot, rawPath)
		if err != nil {
			return "", false, "仅管理员可共享宿主机目录"
		}
	}

	cleanSafe := filepath.Clean(safePath)
	if evalSafe, evalErr := filepath.EvalSymlinks(cleanSafe); evalErr == nil {
		cleanSafe = filepath.Clean(evalSafe)
	}
	if strings.TrimSpace(ownerTC.WorkspaceRoot) != "" {
		cleanRoot := filepath.Clean(ownerTC.WorkspaceRoot)
		if evalRoot, evalErr := filepath.EvalSymlinks(cleanRoot); evalErr == nil {
			cleanRoot = filepath.Clean(evalRoot)
		}
		if cleanSafe == cleanRoot || filepath.Clean(safePath) == filepath.Clean(ownerTC.WorkspaceRoot) {
			return "", false, "默认工作区不支持共享"
		}
	}
	if workspace.IsDisallowedSnapshotRoot(safePath) || workspace.IsDisallowedSnapshotRoot(cleanSafe) {
		return "", false, "系统目录不支持共享"
	}
	return safePath, true, ""
}

type ownerTargetKey struct {
	ownerID  int64
	entityID string
}

// Index is a thread-safe in-memory index of active family shares hydrated from ControlStore.
type Index struct {
	control *store.ControlStore

	mu              sync.RWMutex
	activeUsers     map[int64]bool
	threadShares    map[ownerTargetKey]map[int64]*store.ThreadShareRecord
	workspaceShares map[ownerTargetKey]map[int64]*store.WorkspaceShareRecord
}

func NewIndex(ctrl *store.ControlStore) (*Index, error) {
	idx := &Index{
		control:         ctrl,
		activeUsers:     make(map[int64]bool),
		threadShares:    make(map[ownerTargetKey]map[int64]*store.ThreadShareRecord),
		workspaceShares: make(map[ownerTargetKey]map[int64]*store.WorkspaceShareRecord),
	}
	if ctrl != nil {
		if err := idx.Reload(); err != nil {
			return nil, err
		}
	}
	return idx, nil
}

func (idx *Index) Reload() error {
	if idx == nil || idx.control == nil {
		return nil
	}
	users, err := idx.control.ListActiveUsers()
	if err != nil {
		return err
	}
	thShares, err := idx.control.ListAllThreadShares()
	if err != nil {
		return err
	}
	wsShares, err := idx.control.ListAllWorkspaceShares()
	if err != nil {
		return err
	}

	active := make(map[int64]bool, len(users))
	for _, u := range users {
		active[u.ID] = true
	}
	thMap := make(map[ownerTargetKey]map[int64]*store.ThreadShareRecord)
	for _, rec := range thShares {
		k := ownerTargetKey{ownerID: rec.OwnerUserID, entityID: rec.ThreadID}
		if thMap[k] == nil {
			thMap[k] = make(map[int64]*store.ThreadShareRecord)
		}
		cp := *rec
		thMap[k][rec.TargetUserID] = &cp
	}
	wsMap := make(map[ownerTargetKey]map[int64]*store.WorkspaceShareRecord)
	for _, rec := range wsShares {
		k := ownerTargetKey{ownerID: rec.OwnerUserID, entityID: rec.WorkspaceID}
		if wsMap[k] == nil {
			wsMap[k] = make(map[int64]*store.WorkspaceShareRecord)
		}
		cp := *rec
		wsMap[k][rec.TargetUserID] = &cp
	}

	idx.mu.Lock()
	idx.activeUsers = active
	idx.threadShares = thMap
	idx.workspaceShares = wsMap
	idx.mu.Unlock()
	return nil
}

func (idx *Index) SetUserActive(userID int64, active bool) {
	if idx == nil || userID <= 0 {
		return
	}
	idx.mu.Lock()
	if active {
		idx.activeUsers[userID] = true
	} else {
		delete(idx.activeUsers, userID)
	}
	idx.mu.Unlock()
}

func (idx *Index) UpsertThreadShare(rec *store.ThreadShareRecord) {
	if idx == nil || rec == nil {
		return
	}
	idx.mu.Lock()
	k := ownerTargetKey{ownerID: rec.OwnerUserID, entityID: rec.ThreadID}
	if idx.threadShares[k] == nil {
		idx.threadShares[k] = make(map[int64]*store.ThreadShareRecord)
	}
	cp := *rec
	idx.threadShares[k][rec.TargetUserID] = &cp
	idx.activeUsers[rec.OwnerUserID] = true
	idx.activeUsers[rec.TargetUserID] = true
	idx.mu.Unlock()
}

func (idx *Index) DeleteThreadShare(ownerID int64, threadID string, targetID int64) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	k := ownerTargetKey{ownerID: ownerID, entityID: threadID}
	if m := idx.threadShares[k]; m != nil {
		delete(m, targetID)
		if len(m) == 0 {
			delete(idx.threadShares, k)
		}
	}
	idx.mu.Unlock()
}

func (idx *Index) DeleteThread(ownerID int64, threadID string) []int64 {
	if idx == nil {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	k := ownerTargetKey{ownerID: ownerID, entityID: threadID}
	var targets []int64
	if m := idx.threadShares[k]; m != nil {
		for uid := range m {
			targets = append(targets, uid)
		}
		delete(idx.threadShares, k)
	}
	return targets
}

func (idx *Index) UpsertWorkspaceShare(rec *store.WorkspaceShareRecord) {
	if idx == nil || rec == nil {
		return
	}
	idx.mu.Lock()
	k := ownerTargetKey{ownerID: rec.OwnerUserID, entityID: rec.WorkspaceID}
	if idx.workspaceShares[k] == nil {
		idx.workspaceShares[k] = make(map[int64]*store.WorkspaceShareRecord)
	}
	cp := *rec
	idx.workspaceShares[k][rec.TargetUserID] = &cp
	idx.activeUsers[rec.OwnerUserID] = true
	idx.activeUsers[rec.TargetUserID] = true
	idx.mu.Unlock()
}

func (idx *Index) DeleteWorkspaceShare(ownerID int64, workspaceID string, targetID int64) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	k := ownerTargetKey{ownerID: ownerID, entityID: workspaceID}
	if m := idx.workspaceShares[k]; m != nil {
		delete(m, targetID)
		if len(m) == 0 {
			delete(idx.workspaceShares, k)
		}
	}
	idx.mu.Unlock()
}

func (idx *Index) DeleteWorkspace(ownerID int64, workspaceID string) []int64 {
	if idx == nil {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	k := ownerTargetKey{ownerID: ownerID, entityID: workspaceID}
	var targets []int64
	if m := idx.workspaceShares[k]; m != nil {
		for uid := range m {
			targets = append(targets, uid)
		}
		delete(idx.workspaceShares, k)
	}
	return targets
}

// SnapshotAffectedByUser returns all thread/workspace share pairs involving userID
// as either owner or recipient, used prior to member deletion or disabling.
func (idx *Index) SnapshotAffectedByUser(userID int64) []RevokedPair {
	if idx == nil || userID <= 0 {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var pairs []RevokedPair
	for k, targets := range idx.threadShares {
		for tid := range targets {
			if k.ownerID == userID || tid == userID {
				pairs = append(pairs, RevokedPair{
					OwnerUserID:  k.ownerID,
					TargetUserID: tid,
					TargetType:   store.ShareTargetThread,
					TargetID:     k.entityID,
				})
			}
		}
	}
	for k, targets := range idx.workspaceShares {
		for tid := range targets {
			if k.ownerID == userID || tid == userID {
				pairs = append(pairs, RevokedPair{
					OwnerUserID:  k.ownerID,
					TargetUserID: tid,
					TargetType:   store.ShareTargetWorkspace,
					TargetID:     k.entityID,
				})
			}
		}
	}
	return pairs
}

func (idx *Index) isActiveLocked(userID int64) bool {
	if len(idx.activeUsers) == 0 {
		// Defensive fallback if index was constructed without users loaded (unit tests).
		return userID > 0
	}
	return idx.activeUsers[userID]
}

// WorkspacePermission returns targetID's permission on (ownerID, wsID), or "" if unshared/inactive.
func (idx *Index) WorkspacePermission(ownerID int64, wsID string, targetID int64) string {
	if idx == nil || ownerID <= 0 || targetID <= 0 || ownerID == targetID || wsID == "" {
		return ""
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) || !idx.isActiveLocked(targetID) {
		return ""
	}
	if rec := idx.workspaceShares[ownerTargetKey{ownerID: ownerID, entityID: wsID}][targetID]; rec != nil {
		return rec.Permission
	}
	return ""
}

// DirectThreadPermission returns targetID's direct thread_shares permission on (ownerID, threadID), ignoring workspace inheritance.
func (idx *Index) DirectThreadPermission(ownerID int64, threadID string, targetID int64) string {
	if idx == nil || ownerID <= 0 || targetID <= 0 || ownerID == targetID || threadID == "" {
		return ""
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) || !idx.isActiveLocked(targetID) {
		return ""
	}
	if rec := idx.threadShares[ownerTargetKey{ownerID: ownerID, entityID: threadID}][targetID]; rec != nil {
		return rec.Permission
	}
	return ""
}

// ThreadPermission computes effective permission and share source ("thread"|"workspace") for
// targetID on a non-scheduled thread (ownerID, threadID, wsID, createdSeq).
func (idx *Index) ThreadPermission(ownerID int64, threadID, wsID string, createdSeq uint64, targetID int64) (perm string, source string) {
	if idx == nil || ownerID <= 0 || targetID <= 0 || ownerID == targetID || threadID == "" {
		return "", ""
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) || !idx.isActiveLocked(targetID) {
		return "", ""
	}
	var thPerm string
	if rec := idx.threadShares[ownerTargetKey{ownerID: ownerID, entityID: threadID}][targetID]; rec != nil {
		thPerm = rec.Permission
	}
	var wsPerm string
	if wsID != "" {
		if rec := idx.workspaceShares[ownerTargetKey{ownerID: ownerID, entityID: wsID}][targetID]; rec != nil {
			if rec.IncludeExistingThreads || createdSeq > rec.SharedSinceSeq {
				wsPerm = rec.Permission
			}
		}
	}
	if thPerm == "" && wsPerm == "" {
		return "", ""
	}
	eff := MaxPermission(thPerm, wsPerm)
	if thPerm != "" && (wsPerm == "" || thPerm == eff) {
		return eff, store.ShareTargetThread
	}
	return eff, store.ShareTargetWorkspace
}

// IsThreadActivelyShared reports whether any active family member currently has access to this thread.
func (idx *Index) IsThreadActivelyShared(ownerID int64, threadID, wsID string, createdSeq uint64) bool {
	if idx == nil || ownerID <= 0 || threadID == "" {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) {
		return false
	}
	for uid := range idx.threadShares[ownerTargetKey{ownerID: ownerID, entityID: threadID}] {
		if uid != ownerID && idx.isActiveLocked(uid) {
			return true
		}
	}
	if wsID != "" {
		for uid, rec := range idx.workspaceShares[ownerTargetKey{ownerID: ownerID, entityID: wsID}] {
			if uid != ownerID && idx.isActiveLocked(uid) && (rec.IncludeExistingThreads || createdSeq > rec.SharedSinceSeq) {
				return true
			}
		}
	}
	return false
}

// HasCollaborators distinguishes writable conversations from read-only publication.
func (idx *Index) HasCollaborators(ownerID int64, threadID, wsID string, createdSeq uint64) bool {
	for _, recipient := range idx.RecipientsForThread(ownerID, threadID, wsID, createdSeq) {
		if recipient.Permission == store.SharePermissionCollaborate {
			return true
		}
	}
	return false
}

// RecipientsForThread returns all active recipients with effective access to this thread.
func (idx *Index) RecipientsForThread(ownerID int64, threadID, wsID string, createdSeq uint64) []RecipientAccess {
	if idx == nil || ownerID <= 0 || threadID == "" {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) {
		return nil
	}
	byUser := make(map[int64]RecipientAccess)
	for uid, rec := range idx.threadShares[ownerTargetKey{ownerID: ownerID, entityID: threadID}] {
		if uid == ownerID || !idx.isActiveLocked(uid) {
			continue
		}
		byUser[uid] = RecipientAccess{UserID: uid, Permission: rec.Permission, Source: store.ShareTargetThread}
	}
	if wsID != "" {
		for uid, rec := range idx.workspaceShares[ownerTargetKey{ownerID: ownerID, entityID: wsID}] {
			if uid == ownerID || !idx.isActiveLocked(uid) {
				continue
			}
			if !rec.IncludeExistingThreads && createdSeq <= rec.SharedSinceSeq {
				continue
			}
			if cur, exists := byUser[uid]; exists {
				eff := MaxPermission(cur.Permission, rec.Permission)
				src := cur.Source
				if eff != cur.Permission {
					src = store.ShareTargetWorkspace
				}
				byUser[uid] = RecipientAccess{UserID: uid, Permission: eff, Source: src}
			} else {
				byUser[uid] = RecipientAccess{UserID: uid, Permission: rec.Permission, Source: store.ShareTargetWorkspace}
			}
		}
	}
	out := make([]RecipientAccess, 0, len(byUser))
	for _, a := range byUser {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out
}

// RecipientsForWorkspace returns all active recipients with workspace share access.
func (idx *Index) RecipientsForWorkspace(ownerID int64, wsID string) []RecipientAccess {
	if idx == nil || ownerID <= 0 || wsID == "" {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) {
		return nil
	}
	m := idx.workspaceShares[ownerTargetKey{ownerID: ownerID, entityID: wsID}]
	if len(m) == 0 {
		return nil
	}
	out := make([]RecipientAccess, 0, len(m))
	for uid, rec := range m {
		if uid == ownerID || !idx.isActiveLocked(uid) {
			continue
		}
		out = append(out, RecipientAccess{UserID: uid, Permission: rec.Permission, Source: store.ShareTargetWorkspace})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out
}

func (idx *Index) DirectThreadShares(ownerID int64, threadID string) []*store.ThreadShareRecord {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	m := idx.threadShares[ownerTargetKey{ownerID: ownerID, entityID: threadID}]
	out := make([]*store.ThreadShareRecord, 0, len(m))
	for uid, rec := range m {
		if !idx.isActiveLocked(uid) {
			continue
		}
		cp := *rec
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TargetUserID < out[j].TargetUserID })
	return out
}

func (idx *Index) DirectWorkspaceShares(ownerID int64, wsID string) []*store.WorkspaceShareRecord {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	m := idx.workspaceShares[ownerTargetKey{ownerID: ownerID, entityID: wsID}]
	out := make([]*store.WorkspaceShareRecord, 0, len(m))
	for uid, rec := range m {
		if !idx.isActiveLocked(uid) {
			continue
		}
		cp := *rec
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TargetUserID < out[j].TargetUserID })
	return out
}

func (idx *Index) ThreadSharesByTarget(targetID int64) []*store.ThreadShareRecord {
	if idx == nil || targetID <= 0 {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(targetID) {
		return nil
	}
	var out []*store.ThreadShareRecord
	for k, m := range idx.threadShares {
		if !idx.isActiveLocked(k.ownerID) {
			continue
		}
		if rec := m[targetID]; rec != nil {
			cp := *rec
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (idx *Index) WorkspaceSharesByTarget(targetID int64) []*store.WorkspaceShareRecord {
	if idx == nil || targetID <= 0 {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(targetID) {
		return nil
	}
	var out []*store.WorkspaceShareRecord
	for k, m := range idx.workspaceShares {
		if !idx.isActiveLocked(k.ownerID) {
			continue
		}
		if rec := m[targetID]; rec != nil {
			cp := *rec
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (idx *Index) HasAnySharesFromOwner(ownerID int64) bool {
	if idx == nil || ownerID <= 0 {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.isActiveLocked(ownerID) {
		return false
	}
	for k, m := range idx.threadShares {
		if k.ownerID == ownerID && len(m) > 0 {
			return true
		}
	}
	for k, m := range idx.workspaceShares {
		if k.ownerID == ownerID && len(m) > 0 {
			return true
		}
	}
	return false
}
