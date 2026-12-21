package projection

import (
	"encoding/json"
	"fmt"

	"im-xiaoming/internal/kernel/agenda"
)

type checkpointDoc struct {
	Agenda             agenda.State               `json:"agenda"`
	LastRemoval        uint64                     `json:"lastRemoval,omitempty"`
	LastSeq            uint64                     `json:"lastSeq"`
	Workspaces         map[string]*WorkspaceView  `json:"workspaces"`
	Threads            map[string]*ThreadView     `json:"threads"`
	Turns              map[string][]*TurnView     `json:"turns"`
	AwaitingStart      map[string]string          `json:"awaitingStart,omitempty"`
	Artifacts          map[string]*ArtifactView   `json:"artifacts"`
	Anchors            map[string]*AnchorView     `json:"anchors"`
	Scratches          map[string]*ScratchView    `json:"scratches,omitempty"`
	LearnTopics        map[string]*LearnTopicView `json:"learnTopics"`
	Snapshots          []*SnapshotView            `json:"snapshots"`
	RecentUsage        []UsageEntry               `json:"recentUsage"`
	UsageTotalCost     float64                    `json:"usageTotalCost"`
	UsageTotalTokens   int64                      `json:"usageTotalTokens"`
	UsageUnknownTokens int64                      `json:"usageUnknownTokens"`
	UsageUnpriced      int64                      `json:"usageUnpriced"`
	UsageTotalTurns    int64                      `json:"usageTotalTurns"`
}

func hasNilEntry[T any](items map[string]*T) bool {
	for _, item := range items {
		if item == nil {
			return true
		}
	}
	return false
}

func decodeValidatedCheckpoint(raw []byte, headerSeq, journalMaxSeq uint64) (*TenantState, error) {
	var doc checkpointDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.LastSeq != headerSeq {
		return nil, fmt.Errorf("checkpoint seq mismatch: header=%d doc=%d", headerSeq, doc.LastSeq)
	}
	if headerSeq > journalMaxSeq {
		return nil, fmt.Errorf("checkpoint seq %d exceeds journal max seq %d", headerSeq, journalMaxSeq)
	}
	// A matching sequence alone cannot make a structurally corrupt snapshot
	// safe for bootstrap, orphan recovery or timeline lookups. Fall back to replay.
	if hasNilEntry(doc.Workspaces) || hasNilEntry(doc.Threads) || hasNilEntry(doc.Artifacts) ||
		hasNilEntry(doc.Anchors) || hasNilEntry(doc.Scratches) || hasNilEntry(doc.LearnTopics) {
		return nil, fmt.Errorf("checkpoint contains null entity")
	}
	for _, snap := range doc.Snapshots {
		if snap == nil {
			return nil, fmt.Errorf("checkpoint contains null snapshot")
		}
	}
	tmp := newTenantState()
	if doc.Agenda.Items == nil || doc.Agenda.Runs == nil || doc.Agenda.Seq > headerSeq || hasNilEntry(doc.Agenda.Items) {
		return nil, fmt.Errorf("missing or invalid agenda checkpoint")
	}
	for _, runs := range doc.Agenda.Runs {
		for _, run := range runs {
			if run == nil {
				return nil, fmt.Errorf("invalid agenda run")
			}
		}
	}
	tmp.agenda = doc.Agenda
	tmp.LastSeq = doc.LastSeq
	tmp.lastRemoval = doc.LastRemoval
	tmp.lastCheckpointSeq = doc.LastSeq
	if doc.Workspaces != nil {
		tmp.Workspaces = doc.Workspaces
	}
	if doc.Threads != nil {
		tmp.Threads = doc.Threads
	}
	if doc.Turns != nil {
		tmp.Turns = doc.Turns
	}
	if doc.AwaitingStart != nil {
		tmp.awaitingStart = doc.AwaitingStart
	}
	if doc.Artifacts != nil {
		tmp.Artifacts = doc.Artifacts
	}
	if doc.Anchors != nil {
		tmp.Anchors = doc.Anchors
	}
	if doc.Scratches != nil {
		tmp.Scratches = doc.Scratches
	}
	if doc.LearnTopics != nil {
		tmp.LearnTopics = doc.LearnTopics
	}
	tmp.Snapshots = doc.Snapshots
	tmp.RecentUsage = doc.RecentUsage
	tmp.UsageTotalCost = doc.UsageTotalCost
	tmp.UsageTotalTokens = doc.UsageTotalTokens
	tmp.UsageUnknownTokens = doc.UsageUnknownTokens
	tmp.UsageTotalTurns = doc.UsageTotalTurns
	tmp.UsageUnpriced = doc.UsageUnpriced
	for tid, list := range tmp.Turns {
		for _, t := range list {
			if t == nil || t.ThreadID != tid || t.ID == "" || tmp.turnByID[t.ID] != nil {
				return nil, fmt.Errorf("invalid checkpoint turn in thread %q", tid)
			}
			if t.CreatedSeq == 0 || t.CreatedSeq > t.Revision || t.Revision > headerSeq {
				return nil, fmt.Errorf("invalid turn sequence in thread %q", tid)
			}
			for _, b := range t.Blocks {
				if b.FirstSeq != 0 && (b.FirstSeq < t.CreatedSeq || b.FirstSeq > headerSeq || b.TextBytes <= 0 || b.Gap < 0 || b.Gap > 2) {
					return nil, fmt.Errorf("invalid block position in thread %q", tid)
				}
			}
			tmp.turnByID[t.ID] = t
		}
	}
	for tid, id := range tmp.awaitingStart {
		t := tmp.turnByID[id]
		if t == nil || t.ThreadID != tid || t.Role != "user" || tmp.Threads[tid] == nil {
			return nil, fmt.Errorf("invalid pending checkpoint turn in thread %q", tid)
		}
	}
	return tmp, nil
}

func (s *TenantState) installFromLocked(src *TenantState) {
	s.LastSeq = src.LastSeq
	s.lastRemoval = src.lastRemoval
	s.lastCheckpointSeq = src.lastCheckpointSeq
	s.Workspaces = src.Workspaces
	s.Threads = src.Threads
	s.Turns = src.Turns
	s.turnByID = src.turnByID
	s.awaitingStart = src.awaitingStart
	if s.awaitingStart == nil {
		s.awaitingStart = make(map[string]string)
	}
	s.Artifacts = src.Artifacts
	s.Anchors = src.Anchors
	s.agenda = src.agenda
	s.Scratches = src.Scratches
	s.LearnTopics = src.LearnTopics
	s.Snapshots = src.Snapshots
	s.RecentUsage = src.RecentUsage
	s.UsageTotalCost = src.UsageTotalCost
	s.UsageTotalTokens = src.UsageTotalTokens
	s.UsageUnknownTokens = src.UsageUnknownTokens
	s.UsageTotalTurns = src.UsageTotalTurns
	s.UsageUnpriced = src.UsageUnpriced
}

func (s *TenantState) marshalCheckpoint() (uint64, []byte, error) {
	// Take a fast structural snapshot under RLock (<1ms) and release the lock BEFORE running
	// json.Marshal so high-volume live appends (SendMessage / streaming deltas) never stall on
	// serializing tens of megabytes of historical turn state.
	s.mu.RLock()
	ws := make(map[string]*WorkspaceView, len(s.Workspaces))
	for k, w := range s.Workspaces {
		cp := *w
		ws[k] = &cp
	}
	threads := make(map[string]*ThreadView, len(s.Threads))
	for k, t := range s.Threads {
		threads[k] = t.clone()
	}
	turns := make(map[string][]*TurnView, len(s.Turns))
	for tid, list := range s.Turns {
		copied := make([]*TurnView, len(list))
		for i, t := range list {
			copied[i] = t.clone()
		}
		turns[tid] = copied
	}
	artifacts := make(map[string]*ArtifactView, len(s.Artifacts))
	for k, a := range s.Artifacts {
		artifacts[k] = a.clone()
	}
	anchors := make(map[string]*AnchorView, len(s.Anchors))
	for k, a := range s.Anchors {
		anchors[k] = a.clone()
	}
	scratches := make(map[string]*ScratchView, len(s.Scratches))
	for k, sc := range s.Scratches {
		scratches[k] = sc.clone()
	}
	topics := make(map[string]*LearnTopicView, len(s.LearnTopics))
	for k, l := range s.LearnTopics {
		topics[k] = l.clone()
	}
	snapshots := make([]*SnapshotView, len(s.Snapshots))
	for i, sn := range s.Snapshots {
		snapshots[i] = sn.clone()
	}
	recentUsage := append([]UsageEntry(nil), s.RecentUsage...)
	var awaitingStart map[string]string
	if len(s.awaitingStart) > 0 {
		awaitingStart = make(map[string]string, len(s.awaitingStart))
		for k, v := range s.awaitingStart {
			awaitingStart[k] = v
		}
	}
	doc := checkpointDoc{
		Agenda:             s.agenda.Snapshot(true),
		LastRemoval:        s.lastRemoval,
		LastSeq:            s.LastSeq,
		Workspaces:         ws,
		Threads:            threads,
		Turns:              turns,
		AwaitingStart:      awaitingStart,
		Artifacts:          artifacts,
		Anchors:            anchors,
		Scratches:          scratches,
		LearnTopics:        topics,
		Snapshots:          snapshots,
		RecentUsage:        recentUsage,
		UsageTotalCost:     s.UsageTotalCost,
		UsageTotalTokens:   s.UsageTotalTokens,
		UsageUnknownTokens: s.UsageUnknownTokens,
		UsageTotalTurns:    s.UsageTotalTurns,
		UsageUnpriced:      s.UsageUnpriced,
	}
	s.mu.RUnlock()

	b, err := json.Marshal(doc)
	return doc.LastSeq, b, err
}
