package projection

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/projectbroker"
)

type orphanTurn struct {
	workspaceID string
	threadID    string
	turnID      string
	actorID     string
}

type unstartedUserTurn struct {
	workspaceID string
	threadID    string
	userTurnID  string
	actorID     string
}

// StaleThreadRef identifies an active, non-running thread eligible for auto-archiving.
type StaleThreadRef struct {
	ID          string
	WorkspaceID string
}

type TenantState struct {
	agenda             agenda.State
	lastRemoval        uint64
	mu                 sync.RWMutex
	LastSeq            uint64
	lastCheckpointSeq  uint64
	lastCheckpointAt   time.Time
	lastAccessUnixNano atomic.Int64
	Workspaces         map[string]*WorkspaceView
	Threads            map[string]*ThreadView
	Turns              map[string][]*TurnView
	turnByID           map[string]*TurnView
	awaitingStart      map[string]string // threadID -> accepted user turnID awaiting assistant start
	history            textHistory
	Artifacts          map[string]*ArtifactView
	Anchors            map[string]*AnchorView
	Scratches          map[string]*ScratchView
	LearnTopics        map[string]*LearnTopicView
	Snapshots          []*SnapshotView
	RecentUsage        []UsageEntry // bounded to rolling 24h window
	UsageTotalCost     float64
	UsageTotalTokens   int64
	UsageUnknownTokens int64
	UsageUnpriced      int64
	UsageTotalTurns    int64
}

func newTenantState() *TenantState {
	st := &TenantState{
		Workspaces:    make(map[string]*WorkspaceView),
		Threads:       make(map[string]*ThreadView),
		Turns:         make(map[string][]*TurnView),
		turnByID:      make(map[string]*TurnView),
		awaitingStart: make(map[string]string),
		Artifacts:     make(map[string]*ArtifactView),
		Anchors:       make(map[string]*AnchorView),
		agenda:        agenda.NewState(),
		Scratches:     make(map[string]*ScratchView),
		LearnTopics:   make(map[string]*LearnTopicView),
	}
	st.touch()
	return st
}

func (s *TenantState) touch() {
	s.lastAccessUnixNano.Store(time.Now().UnixNano())
}

func (s *TenantState) hasRunningThreadsLocked() bool {
	// An accepted send is active before the first assistant turn starts.
	if len(s.awaitingStart) > 0 {
		return true
	}
	for _, th := range s.Threads {
		if th.Running {
			return true
		}
	}
	return false
}

func (s *TenantState) hasRunningThreads() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hasRunningThreadsLocked()
}

func (s *TenantState) findOrphanedTurnsLocked() []orphanTurn {
	var orphans []orphanTurn
	for tid, turns := range s.Turns {
		wsID := ""
		if th := s.Threads[tid]; th != nil {
			wsID = th.WorkspaceID
		}
		for _, t := range turns {
			if t.Status == "streaming" {
				orphans = append(orphans, orphanTurn{
					workspaceID: wsID,
					threadID:    tid,
					turnID:      t.ID,
					actorID:     t.ActorID,
				})
			}
		}
	}
	return orphans
}

func (s *TenantState) findUnstartedUserTurnsLocked() []unstartedUserTurn {
	if len(s.awaitingStart) == 0 {
		return nil
	}
	var out []unstartedUserTurn
	for tid, userTurnID := range s.awaitingStart {
		if userTurnID == "" {
			continue
		}
		th := s.Threads[tid]
		if th == nil || th.Running {
			continue
		}
		userTurn := s.turnByID[userTurnID]
		if userTurn == nil || userTurn.ThreadID != tid {
			continue
		}
		hasStreaming := false
		for _, t := range s.Turns[tid] {
			if t != nil && t.Status == "streaming" {
				hasStreaming = true
				break
			}
		}
		if hasStreaming {
			continue
		}
		wsID := th.WorkspaceID
		if wsID == "" {
			wsID = userTurn.WorkspaceID
		}
		actorID := th.AgentID
		if actorID == "" && th.Kind == "group" {
			actorID = th.GroupHostID
			if actorID == "" && len(th.GroupMembers) > 0 {
				actorID = th.GroupMembers[0]
			}
		}
		if actorID == "" {
			actorID = "system"
		}
		out = append(out, unstartedUserTurn{
			workspaceID: wsID,
			threadID:    tid,
			userTurnID:  userTurnID,
			actorID:     actorID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].threadID < out[j].threadID })
	return out
}

func (s *TenantState) ScheduledContexts(actionID string) []*ThreadView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var contexts []*ThreadView
	for _, thread := range s.Threads {
		if thread.ScheduledJobID == actionID {
			contexts = append(contexts, thread.clone())
		}
	}
	sort.Slice(contexts, func(left, right int) bool { return contexts[left].UpdatedAt.After(contexts[right].UpdatedAt) })
	return contexts
}

func (s *TenantState) AgendaSnapshot() (agenda.State, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agenda.Snapshot(true), s.LastSeq
}

func (s *TenantState) Bootstrap() BootstrapPayload {
	s.mu.RLock()
	defer s.mu.RUnlock()
	wsList := make([]*WorkspaceView, 0, len(s.Workspaces))
	for _, w := range s.Workspaces {
		cp := *w
		wsList = append(wsList, &cp)
	}
	sort.Slice(wsList, func(i, j int) bool { return wsList[i].CreatedAt.Before(wsList[j].CreatedAt) })

	var background []string
	thList := make([]*ThreadView, 0, len(s.Threads))
	for _, t := range s.Threads {
		if t.ScheduledJobID != "" {
			background = append(background, t.ID)
			continue
		}
		thList = append(thList, t.clone())
	}
	sort.Slice(thList, func(i, j int) bool {
		if thList[i].Pinned != thList[j].Pinned {
			return thList[i].Pinned
		}
		return thList[i].UpdatedAt.After(thList[j].UpdatedAt)
	})

	artList := make([]*ArtifactView, 0, len(s.Artifacts))
	for _, a := range s.Artifacts {
		artList = append(artList, a.clone())
	}
	ancList := make([]*AnchorView, 0, len(s.Anchors))
	for _, a := range s.Anchors {
		ancList = append(ancList, a.clone())
	}
	scratchList := make([]*ScratchView, 0, len(s.Scratches))
	for _, sc := range s.Scratches {
		scratchList = append(scratchList, sc.clone())
	}
	sort.Slice(scratchList, func(i, j int) bool { return scratchList[i].UpdatedAt.After(scratchList[j].UpdatedAt) })
	learnList := make([]*LearnTopicView, 0, len(s.LearnTopics))
	for _, l := range s.LearnTopics {
		learnList = append(learnList, l.clone())
	}
	snaps := make([]*SnapshotView, 0, len(s.Snapshots))
	for _, sn := range s.Snapshots {
		snaps = append(snaps, sn.cloneSlim())
	}
	cutoff24h := time.Now().UTC().Add(-24 * time.Hour)
	recentUsage := make([]UsageEntry, 0, len(s.RecentUsage))
	for _, u := range s.RecentUsage {
		if !u.Timestamp.Before(cutoff24h) {
			recentUsage = append(recentUsage, u)
		}
	}
	return BootstrapPayload{
		Agenda:           s.agenda.Snapshot(false),
		ScheduledThreads: background,
		Seq:              s.LastSeq,
		Workspaces:       wsList,
		Threads:          thList,
		Artifacts:        artList,
		Anchors:          ancList,
		Scratches:        scratchList,
		LearnTopics:      learnList,
		Snapshots:        snaps,
		Usage:            s.usageSummaryLocked(),
		RecentUsage:      recentUsage,
	}
}

func (s *TenantState) PracticeScope(id string) (WorkspaceView, uint64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ws := s.Workspaces[id]
	if ws == nil || ws.Archived {
		return WorkspaceView{}, s.LastSeq, false
	}
	return *ws, s.LastSeq, true
}

func (s *TenantState) GetWorkspace(id string) (*WorkspaceView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w, ok := s.Workspaces[id]
	if !ok {
		return nil, false
	}
	cp := *w
	return &cp, true
}

// WorkspacePaths returns a snapshot map of workspaceID -> absolute path.
func (s *TenantState) WorkspacePaths() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.Workspaces) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.Workspaces))
	for id, w := range s.Workspaces {
		if w != nil && w.Path != "" {
			out[id] = w.Path
		}
	}
	return out
}

// AcceptedProjectFiles grants eligibility for the next picker only. A fresh
// scan and explicit approval are required even for a previously created file.
func (s *TenantState) AcceptedProjectFiles(workspaceID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var paths []string
	for _, turn := range s.turnByID {
		if turn.WorkspaceID == workspaceID && turn.Patch != nil && turn.Patch.Status == "applied" {
			paths = append(paths, turn.Patch.Added...)
		}
	}
	return paths
}

// PatchForTurn binds the immutable review to its original actor and workspace.
func (s *TenantState) PatchForTurn(ws, thread, turnID string) (projectbroker.View, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t := s.turnByID[turnID]
	th := s.Threads[thread]
	if th == nil || th.WorkspaceID != ws || t == nil || t.ThreadID != thread || t.WorkspaceID != ws || t.Patch == nil {
		return projectbroker.View{}, "", false
	}
	return *t.Patch, t.ActorID, true
}

func (s *TenantState) GetThread(id string) (*ThreadView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.Threads[id]
	if !ok {
		return nil, false
	}
	return t.clone(), true
}

// QueuedThreadIDs returns IDs of all threads that currently hold persisted queued items,
// ordered deterministically by thread ID without cloning unrelated projection collections.
func (s *TenantState) QueuedThreadIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []string
	for id, t := range s.Threads {
		if t != nil && len(t.Queue) > 0 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// FindStaleThreads returns all non-archived, non-running threads whose last activity
// timestamp is at or before cutoff, ordered deterministically by ID.
func (s *TenantState) FindStaleThreads(cutoff time.Time) []StaleThreadRef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []StaleThreadRef
	for _, t := range s.Threads {
		if t == nil || t.Archived || t.Running || len(t.Queue) > 0 || s.awaitingStart[t.ID] != "" {
			continue
		}
		lastActive := t.UpdatedAt
		if lastActive.IsZero() {
			lastActive = t.CreatedAt
		}
		if lastActive.IsZero() || lastActive.After(cutoff) {
			continue
		}
		out = append(out, StaleThreadRef{
			ID:          t.ID,
			WorkspaceID: t.WorkspaceID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *TenantState) GetArtifact(id string) (*ArtifactView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.Artifacts[id]
	if !ok || a == nil {
		return nil, false
	}
	return a.clone(), true
}

func (s *TenantState) GetAnchor(id string) (*AnchorView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.Anchors[id]
	if !ok {
		return nil, false
	}
	return a.clone(), true
}

func (s *TenantState) GetLearnTopic(id string) (*LearnTopicView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.LearnTopics[id]
	if !ok {
		return nil, false
	}
	return t.clone(), true
}

func (s *TenantState) UsageSummary() UsageSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.usageSummaryLocked()
}

func (s *TenantState) usageSummaryLocked() UsageSummary {
	now := time.Now().UTC()
	c2h := now.Add(-2 * time.Hour)
	c24h := now.Add(-24 * time.Hour)
	out := UsageSummary{
		CostTotalUSD:      s.UsageTotalCost,
		TokensTotal:       s.UsageTotalTokens,
		UnknownTokenTurns: s.UsageUnknownTokens,
		TurnsTotal:        s.UsageTotalTurns,
		UnpricedTurns:     s.UsageUnpriced,
	}
	for _, u := range s.RecentUsage {
		if !u.Timestamp.Before(c24h) {
			out.CostDayUSD += u.CostUSD
			if u.CostSource == CostUnavailable {
				out.Unpriced24hTurns++
			}
		}
		if !u.Timestamp.Before(c2h) {
			out.Cost2hUSD += u.CostUSD
			if u.CostSource == CostUnavailable {
				out.Unpriced2hTurns++
			}
		}
	}
	return out
}
