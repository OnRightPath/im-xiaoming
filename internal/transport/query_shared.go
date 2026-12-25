package transport

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

type ownThreadShareMeta struct {
	IsShared   bool                    `json:"isShared"`
	SharedWith []share.ParticipantView `json:"sharedWith"`
	Summary    *share.SummaryView      `json:"summary,omitempty"`
}

type ownWorkspaceShareMeta struct {
	IsShared          bool                    `json:"isShared"`
	CanShare          bool                    `json:"canShare"`
	CannotShareReason string                  `json:"cannotShareReason,omitempty"`
	SharedWith        []share.ParticipantView `json:"sharedWith"`
	Summary           *share.SummaryView      `json:"summary,omitempty"`
}

type ownSharesPayload struct {
	Threads    map[string]ownThreadShareMeta    `json:"threads"`
	Workspaces map[string]ownWorkspaceShareMeta `json:"workspaces"`
}

type sharedPayload struct {
	Workspaces []map[string]any `json:"workspaces"`
	Threads    []map[string]any `json:"threads"`
	Artifacts  []map[string]any `json:"artifacts"`
	Anchors    []map[string]any `json:"anchors"`
	Snapshots  []map[string]any `json:"snapshots"`
}

func parseOwnerUserIDQuery(r *http.Request, tc *tenant.Context) (int64, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("ownerUserId"))
	if raw == "" {
		return tc.UserID, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0, false
	}
	if id == 0 {
		return tc.UserID, true
	}
	return id, true
}

func (s *Server) HandleContacts(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	contacts := s.listFamilyMembers(tc.UserID)
	incoming := s.listIncomingContactRequests(tc.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"contacts":         contacts,
		"incomingRequests": incoming,
	})
}

func (s *Server) HandleFamilyMembers(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	members := s.listFamilyMembers(tc.UserID)
	incoming := s.listIncomingContactRequests(tc.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"members":          members,
		"incomingRequests": incoming,
	})
}

func (s *Server) HandleQueryShared(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	familyMembers, contactRequests, ownShares, shared := s.buildSharedBundle(tc, nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"familyMembers":   familyMembers,
		"contactRequests": contactRequests,
		"ownShares":       ownShares,
		"shared":          shared,
	})
}

func (s *Server) listFamilyMembers(userID int64) []share.ContactView {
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

func (s *Server) listIncomingContactRequests(userID int64) []share.ContactRequestView {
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

func (s *Server) buildSharedBundle(tc *tenant.Context, ownBoot *projection.BootstrapPayload) ([]share.ContactView, []share.ContactRequestView, ownSharesPayload, sharedPayload) {
	ownShares := ownSharesPayload{
		Threads:    map[string]ownThreadShareMeta{},
		Workspaces: map[string]ownWorkspaceShareMeta{},
	}
	shared := sharedPayload{
		Workspaces: []map[string]any{},
		Threads:    []map[string]any{},
		Artifacts:  []map[string]any{},
		Anchors:    []map[string]any{},
		Snapshots:  []map[string]any{},
	}

	var userID int64
	if tc != nil {
		userID = tc.UserID
	}
	familyMembers := s.listFamilyMembers(userID)
	contactRequests := s.listIncomingContactRequests(userID)

	usersMap := map[int64]*store.UserRecord{}
	if s.control != nil {
		if list, err := s.control.ListActiveUsers(); err == nil {
			for _, u := range list {
				usersMap[u.ID] = u
			}
		}
	}

	if s.shares == nil || tc == nil {
		return familyMembers, contactRequests, ownShares, shared
	}

	// 1. Build ownShares for tc's own workspaces & threads.
	var boot projection.BootstrapPayload
	if ownBoot != nil {
		boot = *ownBoot
	} else if st, err := s.proj.StateFor(tc.UserID); err == nil {
		boot = st.Bootstrap()
	}

	ownSummaries := map[string]*share.SummaryView{}
	if s.control != nil {
		if recs, err := s.control.ListShareSummariesByOwner(tc.UserID); err == nil {
			for _, rec := range recs {
				ownSummaries[rec.TargetType+":"+rec.TargetID] = share.SummaryViewFromRecord(rec)
			}
		}
	}

	for _, ws := range boot.Workspaces {
		if ws == nil {
			continue
		}
		_, canShare, reason := share.CanShareWorkspace(tc, ws)
		directWS := s.shares.DirectWorkspaceShares(tc.UserID, ws.ID)
		participants := make([]share.ParticipantView, 0, len(directWS))
		for _, rec := range directWS {
			u := usersMap[rec.TargetUserID]
			if u == nil {
				continue
			}
			participants = append(participants, share.ParticipantView{
				UserID:                 u.ID,
				Username:               u.Username,
				DisplayName:            share.DisplayName(u),
				Permission:             rec.Permission,
				IncludeExistingThreads: rec.IncludeExistingThreads,
			})
		}
		ownShares.Workspaces[ws.ID] = ownWorkspaceShareMeta{
			IsShared:          len(participants) > 0,
			CanShare:          canShare,
			CannotShareReason: reason,
			SharedWith:        participants,
			Summary:           ownSummaries[store.ShareTargetWorkspace+":"+ws.ID],
		}
	}

	for _, th := range boot.Threads {
		if th == nil || th.ScheduledJobID != "" {
			continue
		}
		participants := s.threadParticipants(tc.UserID, th, usersMap)
		sum := ownSummaries[store.ShareTargetThread+":"+th.ID]
		if len(participants) > 0 || sum != nil {
			ownShares.Threads[th.ID] = ownThreadShareMeta{
				IsShared:   len(participants) > 0,
				SharedWith: participants,
				Summary:    sum,
			}
		}
	}

	// 2. Build shared-with-me workspaces, threads, artifacts, anchors, snapshots.
	ownerStates := map[int64]*projection.TenantState{}
	ownerBoots := map[int64]projection.BootstrapPayload{}
	ownerSummaries := map[int64]map[string]*share.SummaryView{}
	loadOwner := func(ownerID int64) (*store.UserRecord, *tenant.Context, *projection.TenantState, *projection.BootstrapPayload) {
		ownerRec := usersMap[ownerID]
		if ownerRec == nil {
			return nil, nil, nil, nil
		}
		ownerTC := s.auth.TenantContext(ownerRec)
		st, ok := ownerStates[ownerID]
		if !ok {
			var err error
			st, err = s.proj.StateFor(ownerID)
			if err != nil {
				return nil, nil, nil, nil
			}
			ownerStates[ownerID] = st
			ownerBoots[ownerID] = st.Bootstrap()
			sm := map[string]*share.SummaryView{}
			if recs, err := s.control.ListShareSummariesByOwner(ownerID); err == nil {
				for _, rec := range recs {
					sm[rec.TargetType+":"+rec.TargetID] = share.SummaryViewFromRecord(rec)
				}
			}
			ownerSummaries[ownerID] = sm
		}
		b := ownerBoots[ownerID]
		return ownerRec, ownerTC, st, &b
	}

	// Shared workspaces received by tc.
	type ownerWSKey struct {
		ownerID int64
		wsID    string
	}
	sharedWSKeys := map[ownerWSKey]*store.WorkspaceShareRecord{}
	for _, wsRec := range s.shares.WorkspaceSharesByTarget(tc.UserID) {
		ownerRec, ownerTC, st, ownerBoot := loadOwner(wsRec.OwnerUserID)
		if ownerRec == nil || st == nil {
			continue
		}
		wsView, ok := st.GetWorkspace(wsRec.WorkspaceID)
		if !ok {
			continue
		}
		if _, canShare, _ := share.CanShareWorkspace(ownerTC, wsView); !canShare {
			continue
		}
		sharedWSKeys[ownerWSKey{ownerID: wsRec.OwnerUserID, wsID: wsRec.WorkspaceID}] = wsRec
		wsSharedWith := s.workspaceParticipants(wsRec.OwnerUserID, wsRec.WorkspaceID, usersMap)
		sum := ownerSummaries[wsRec.OwnerUserID][store.ShareTargetWorkspace+":"+wsRec.WorkspaceID]
		shared.Workspaces = append(shared.Workspaces, sanitizeSharedWorkspaceView(wsView, ownerRec, tc.IsAdmin(), wsRec.Permission, wsSharedWith, sum))

		// Include artifacts, anchors, and non-isolated snapshots scoped strictly to this shared workspace.
		artIDs := map[string]bool{}
		for _, art := range ownerBoot.Artifacts {
			if art == nil || art.WorkspaceID != wsRec.WorkspaceID {
				continue
			}
			artIDs[art.ID] = true
			shared.Artifacts = append(shared.Artifacts, addOwnerIDField(art, wsRec.OwnerUserID))
		}
		for _, anc := range ownerBoot.Anchors {
			if anc == nil || !artIDs[anc.ArtifactID] {
				continue
			}
			shared.Anchors = append(shared.Anchors, addOwnerIDField(anc, wsRec.OwnerUserID))
		}
		for _, snap := range ownerBoot.Snapshots {
			if snap == nil || snap.WorkspaceID != wsRec.WorkspaceID || snap.TreeID != "" {
				continue
			}
			shared.Snapshots = append(shared.Snapshots, addOwnerIDField(snap, wsRec.OwnerUserID))
		}
	}

	// Shared threads received by tc (union of direct thread_shares + visible threads in shared workspaces).
	type ownerThreadKey struct {
		ownerID  int64
		threadID string
	}
	seenThreads := map[ownerThreadKey]bool{}
	type sharedThreadEntry struct {
		updatedAt int64
		view      map[string]any
	}
	var threadEntries []sharedThreadEntry

	addSharedThread := func(ownerID int64, ownerRec *store.UserRecord, st *projection.TenantState, th *projection.ThreadView) {
		if th == nil || th.ScheduledJobID != "" {
			return
		}
		tk := ownerThreadKey{ownerID: ownerID, threadID: th.ID}
		if seenThreads[tk] {
			return
		}
		perm, source, allowed := s.authorizeCrossTenantThread(ownerID, tc, st, th)
		if !allowed {
			return
		}
		seenThreads[tk] = true
		wsName := ""
		if w, ok := st.GetWorkspace(th.WorkspaceID); ok {
			wsName = w.Name
		}
		participants := s.threadParticipants(ownerID, th, usersMap)
		sum := ownerSummaries[ownerID][store.ShareTargetThread+":"+th.ID]
		threadEntries = append(threadEntries, sharedThreadEntry{
			updatedAt: th.UpdatedAt.UnixNano(),
			view:      sanitizeSharedThreadView(th, ownerRec, wsName, perm, source, participants, sum),
		})
	}

	// Direct thread shares first.
	for _, thRec := range s.shares.ThreadSharesByTarget(tc.UserID) {
		ownerRec, _, st, _ := loadOwner(thRec.OwnerUserID)
		if ownerRec == nil || st == nil {
			continue
		}
		if th, ok := st.GetThread(thRec.ThreadID); ok {
			addSharedThread(thRec.OwnerUserID, ownerRec, st, th)
		}
	}
	// Threads visible through shared workspaces.
	for key := range sharedWSKeys {
		ownerRec, _, st, ownerBoot := loadOwner(key.ownerID)
		if ownerRec == nil || st == nil || ownerBoot == nil {
			continue
		}
		for _, th := range ownerBoot.Threads {
			if th == nil || th.WorkspaceID != key.wsID || th.ScheduledJobID != "" {
				continue
			}
			addSharedThread(key.ownerID, ownerRec, st, th)
		}
	}

	sort.Slice(threadEntries, func(i, j int) bool {
		return threadEntries[i].updatedAt > threadEntries[j].updatedAt
	})
	for _, ent := range threadEntries {
		shared.Threads = append(shared.Threads, ent.view)
	}

	return familyMembers, contactRequests, ownShares, shared
}

func (s *Server) threadParticipants(ownerUserID int64, th *projection.ThreadView, users map[int64]*store.UserRecord) []share.ParticipantView {
	directMap := map[int64]bool{}
	for _, rec := range s.shares.DirectThreadShares(ownerUserID, th.ID) {
		directMap[rec.TargetUserID] = true
	}
	recipients := s.shares.RecipientsForThread(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq)
	out := make([]share.ParticipantView, 0, len(recipients))
	for _, r := range recipients {
		u := users[r.UserID]
		if u == nil {
			continue
		}
		out = append(out, share.ParticipantView{
			UserID:       u.ID,
			Username:     u.Username,
			DisplayName:  share.DisplayName(u),
			Permission:   r.Permission,
			ViaWorkspace: !directMap[r.UserID],
		})
	}
	return out
}

func (s *Server) workspaceParticipants(ownerUserID int64, wsID string, users map[int64]*store.UserRecord) []share.ParticipantView {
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

func sanitizeSharedWorkspaceView(ws *projection.WorkspaceView, owner *store.UserRecord, recipientIsAdmin bool, perm string, sharedWith []share.ParticipantView, summary *share.SummaryView) map[string]any {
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

func sanitizeSharedThreadView(th *projection.ThreadView, owner *store.UserRecord, wsName, perm, source string, sharedWith []share.ParticipantView, summary *share.SummaryView) map[string]any {
	cp := *th
	cp.ACPSessionID = ""
	cp.ACPSessions = nil
	cp.Directory = nil
	cp.SavedTrees = nil
	cp.PendingWrite = ""
	cp.GuestPhase = ""
	cp.WriteNotice = ""
	cp.ReviewedSeq = 0
	b, _ := json.Marshal(cp)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	m["ownerUserId"] = owner.ID
	m["ownerUsername"] = owner.Username
	m["ownerName"] = share.DisplayName(owner)
	m["workspaceName"] = wsName
	m["sharePermission"] = perm
	m["shareSource"] = source
	m["isShared"] = true
	m["sharedWith"] = sharedWith
	if summary != nil {
		m["summary"] = summary
	}
	return m
}

func addOwnerIDField(v any, ownerID int64) map[string]any {
	b, _ := json.Marshal(v)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	m["ownerUserId"] = ownerID
	return m
}

func filterSharedTurns(turns []*projection.TurnView) []*projection.TurnView {
	out := make([]*projection.TurnView, 0, len(turns))
	for round, targets := range projection.DialogueRounds(turns) {
		if !targets.Native() {
			continue
		}
		for _, t := range round {
			if t == nil {
				continue
			}
			cp := *t
			cp.Patch = nil
			out = append(out, &cp)
		}
	}
	return out
}

// authorizeCrossTenantThread verifies recipient read/collaborate permission on owner's thread,
// re-checking share.CanShareWorkspace whenever access is granted via a workspace share
// (defense-in-depth against runtime admin demotion or workspace path policy changes).
func (s *Server) authorizeCrossTenantThread(ownerUserID int64, actorTC *tenant.Context, st *projection.TenantState, th *projection.ThreadView) (string, string, bool) {
	if s.shares == nil || actorTC == nil || th == nil || th.ScheduledJobID != "" {
		return "", "", false
	}
	perm, source := s.shares.ThreadPermission(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq, actorTC.UserID)
	if perm == "" {
		return "", "", false
	}
	if source == store.ShareTargetWorkspace && th.WorkspaceID != "" {
		if !s.isOwnerWorkspaceShareable(ownerUserID, st, th.WorkspaceID) {
			// Fall back to direct thread share if one still exists.
			if directPerm := s.shares.DirectThreadPermission(ownerUserID, th.ID, actorTC.UserID); directPerm != "" {
				return directPerm, store.ShareTargetThread, true
			}
			return "", "", false
		}
	}
	return perm, source, true
}

func (s *Server) isOwnerWorkspaceShareable(ownerUserID int64, st *projection.TenantState, wsID string) bool {
	if s.control == nil || s.auth == nil || wsID == "" {
		return false
	}
	ownerRec, err := s.control.GetUserByID(ownerUserID)
	if err != nil || ownerRec == nil || ownerRec.Disabled {
		return false
	}
	if st == nil && s.proj != nil {
		st, err = s.proj.StateFor(ownerUserID)
		if err != nil {
			return false
		}
	}
	if st == nil {
		return false
	}
	wsView, ok := st.GetWorkspace(wsID)
	if !ok {
		return false
	}
	_, canShare, _ := share.CanShareWorkspace(s.auth.TenantContext(ownerRec), wsView)
	return canShare
}

// findNonIsolatedToolTurnID verifies that (turnID, toolCallID) belongs to a live,
// non-isolated turn in threadID so omitting turnId can never expose isolated or deleted
// tool I/O from the raw journal table.
func findNonIsolatedToolTurnID(st *projection.TenantState, threadID, turnID, toolCallID string) (string, bool) {
	if st == nil || threadID == "" || toolCallID == "" {
		return "", false
	}
	safeTurns := filterSharedTurns(st.ThreadSnapshot(threadID).Turns)
	for _, t := range safeTurns {
		if t == nil {
			continue
		}
		if turnID != "" && t.ID != turnID {
			continue
		}
		for _, tc := range t.Tools {
			if tc.ToolCallID == toolCallID {
				return t.ID, true
			}
		}
	}
	return "", false
}
