package projection

import (
	"slices"
	"sort"

	"github.com/google/uuid"
)

// ThreadFork refers to the parent's prefix immediately before this event.
// The client loads that history through the normal paged timeline.
type ThreadFork struct {
	ThreadView
	CopiedTurns int `json:"copiedTurns"`
}

// ForkPoint reads the boundary and metadata at one sequence without loading
// any message bodies. A negative count denotes a missing or deleted turn.
func (s *TenantState) ForkPoint(threadID, upTo string, exclude bool) (*ThreadView, int, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	th := s.Threads[threadID]
	if th == nil {
		return nil, 0, s.LastSeq
	}
	turns := s.Turns[threadID]
	count := len(turns)
	if upTo != "" {
		t := s.turnByID[upTo]
		if t == nil || t.ThreadID != threadID {
			return th.clone(), -1, s.LastSeq
		}
		count = sort.Search(len(turns), func(i int) bool { return turns[i].CreatedSeq >= t.CreatedSeq })
		if count == len(turns) || turns[count].ID != upTo {
			return th.clone(), -1, s.LastSeq
		}
		if !exclude {
			count++
		}
	}
	return th.clone(), count, s.LastSeq
}

// IDs must be independent of the parent and identical after journal replay.
func forkID(threadID, id string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("im-xiaoming.fork/"+threadID+"/"+id)).String()
}

func (s *TenantState) inheritTurns(fork ThreadFork, seq uint64) {
	parent := s.Turns[fork.ParentThreadID]
	if fork.CopiedTurns <= 0 || fork.CopiedTurns > len(parent) {
		return
	}
	turns := make([]*TurnView, fork.CopiedTurns)
	for i, src := range parent[:fork.CopiedTurns] {
		t := src.clone()
		t.ID, t.ThreadID = forkID(fork.ID, src.ID), fork.ID
		// Keep the original creation order for pagination, but index these
		// as newly visible documents in incremental search.
		t.Revision = seq
		if t.WorkspaceID == "" && t.Snapshot != nil {
			t.WorkspaceID = t.Snapshot.WorkspaceID
		}
		if t.WorkspaceID == "" {
			t.WorkspaceID = fork.WorkspaceID
		}
		if t.Role == "assistant" {
			if t.ActorID == "" {
				t.ActorID = fork.AgentID
			}
			if t.TextSource.TurnID == "" {
				t.TextSource = TurnSource{ThreadID: src.ThreadID, TurnID: src.ID}
			}
			if t.Status == "streaming" {
				t.Status = "cancelled"
			}
			t.Background, t.Patch, t.AskCards = false, nil, nil
			t.Permissions = nil
			t.Blocks = slices.DeleteFunc(t.Blocks, func(b TurnBlock) bool { return b.Kind == "permission" })
			s.releaseTurnText(t)
			for j := range t.Tools {
				// Only the compact tool summary belongs to the new thread.
				t.Tools[j].HasDetails = false
			}
			if t.RecoveryForTurnID != "" {
				t.RecoveryForTurnID = forkID(fork.ID, t.RecoveryForTurnID)
			}
		}
		if snap := t.Snapshot; snap != nil {
			snap.ID = forkID(fork.ID, snap.ID)
			snap.ThreadID, snap.TurnID = fork.ID, t.ID
			if snap.WorkspaceID == "" {
				snap.WorkspaceID = t.WorkspaceID
			}
		}
		turns[i] = t
		s.turnByID[t.ID] = t
	}
	// Preserve local-only routing even when the evidence was an export
	// approval on a legacy turn. The approval itself stays with the parent.
	start := 0
	for round, targets := range DialogueRounds(parent[:fork.CopiedTurns]) {
		if len(targets) > 0 {
			turns[start].IsolatedTargets = targets
		}
		start += len(round)
	}
	s.Turns[fork.ID] = turns
}
