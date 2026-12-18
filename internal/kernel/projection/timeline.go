package projection

import (
	"context"
	"log/slog"
	"slices"
	"sort"
)

type TimelineOptions struct {
	Limit  int
	Before uint64 // exclusive creation sequence; still valid after a deletion
	Slim   bool
}

func (s *TenantState) HasSnapshot(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, snap := range s.Snapshots {
		if snap.ID == id {
			return true
		}
	}
	return false
}

func (s *TenantState) FindSnapshot(workspaceID, snapshotID, beforeOID string) *SnapshotView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var match *SnapshotView
	for _, snapshot := range s.Snapshots {
		if snapshot.WorkspaceID != workspaceID || snapshot.BeforeOID != beforeOID {
			continue
		}
		if snapshotID != "" && snapshot.ID != snapshotID {
			continue
		}
		if match != nil {
			return nil
		}
		match = snapshot
	}
	return match.cloneSlim()
}

type TimelinePage struct {
	history textHistory
	Turns   []*TurnView
	Seq     uint64
	Before  uint64
	HasMore bool
}

// Copy a consistent window, then release the lock before doing disk I/O.
// Extend the window to the question so every answer can be regenerated.
func (s *TenantState) timelineWindow(threadID string, opts TimelineOptions) TimelinePage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	turns := s.Turns[threadID]
	if opts.Before > 0 {
		end := sort.Search(len(turns), func(i int) bool { return turns[i].CreatedSeq >= opts.Before })
		turns = turns[:end]
	}
	start := 0
	if opts.Limit > 0 && len(turns) > opts.Limit {
		start = len(turns) - opts.Limit
		for start > 0 && turns[start].Role != "user" {
			start--
		}
	}
	page := TimelinePage{history: s.history, Seq: s.LastSeq, HasMore: start > 0, Turns: make([]*TurnView, 0, len(turns)-start)}
	if page.HasMore {
		page.Before = turns[start].CreatedSeq
	}
	for _, t := range turns[start:] {
		if opts.Slim {
			page.Turns = append(page.Turns, t.cloneSlim())
		} else {
			page.Turns = append(page.Turns, t.clone())
		}
	}
	return page
}

func (s *TenantState) ReadTimeline(ctx context.Context, threadID string, opts TimelineOptions) (TimelinePage, error) {
	page := s.timelineWindow(threadID, opts)
	if err := s.history.read(ctx, page.Turns, page.Seq, "text"); err != nil {
		return TimelinePage{}, err
	}

	if err := s.history.read(ctx, page.Turns, page.Seq, "thought"); err != nil {
		return TimelinePage{}, err
	}
	return page, nil
}

// ThreadSnapshot copies metadata at a fixed sequence without reading bodies.
// Callers can filter the turns before loading any assistant text.
func (s *TenantState) ThreadSnapshot(threadID string) TimelinePage {
	return s.timelineWindow(threadID, TimelineOptions{})
}

// VisitText streams visible text for a selection from this snapshot. Refill
// private blocks so overlapping selections can reuse the snapshot safely.
func (p TimelinePage) VisitText(ctx context.Context, turns []*TurnView, visit func(*TurnView) bool) error {
	for batch := range slices.Chunk(turns, 32) {
		if err := ctx.Err(); err != nil {
			return err
		}
		copies := make([]*TurnView, 0, len(batch))
		for _, t := range batch {
			if t == nil {
				continue
			}
			cp := *t
			cp.Blocks = slices.Clone(t.Blocks)
			copies = append(copies, &cp)
		}
		if err := p.history.read(ctx, copies, p.Seq, "text"); err != nil {
			return err
		}
		for _, t := range copies {
			if !visit(t) {
				return nil
			}
		}
	}
	return nil
}

func (s *TenantState) ThreadTimeline(threadID string) ([]*TurnView, uint64) {
	page, err := s.ReadTimeline(context.Background(), threadID, TimelineOptions{})
	if err != nil {
		slog.Error("read thread history", "err", err)
	}
	return page.Turns, page.Seq
}

func (s *TenantState) ThreadTimelineSlim(threadID string) ([]*TurnView, uint64) {
	page, err := s.ReadTimeline(context.Background(), threadID, TimelineOptions{Slim: true})
	if err != nil {
		slog.Error("read thread history", "err", err)
	}
	return page.Turns, page.Seq
}

// TurnIdentity checks client IDs against the original user message.
func (s *TenantState) TurnIdentity(id string) (threadID, role, content string, found bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if turn := s.turnByID[id]; turn != nil {
		return turn.ThreadID, turn.Role, turn.Content, true
	}
	return "", "", "", false
}

func (s *TenantState) ReadThinking(ctx context.Context, threadID, turnID string) (string, []string, bool, error) {
	s.mu.RLock()
	t := s.turnByID[turnID]
	if t == nil || (threadID != "" && t.ThreadID != threadID) {
		s.mu.RUnlock()
		return "", nil, false, nil
	}
	if thread := s.Threads[t.ThreadID]; thread != nil && thread.ScheduledJobID != "" {
		s.mu.RUnlock()
		return "", nil, false, nil
	}
	turn, seq := t.clone(), s.LastSeq
	s.mu.RUnlock()
	if err := s.history.read(ctx, []*TurnView{turn}, seq, "thought"); err != nil {
		return "", nil, false, err
	}
	var blocks []string
	for _, b := range turn.Blocks {
		if b.Kind == "thought" {
			blocks = append(blocks, b.Text)
		}
	}
	return turn.Thinking, blocks, true, nil
}

func (s *TenantState) GetTurnThinkingDetail(threadID, turnID string) (string, []string, bool) {
	text, blocks, ok, err := s.ReadThinking(context.Background(), threadID, turnID)
	if err != nil {
		slog.Error("read thinking detail", "err", err)
	}
	return text, blocks, ok
}

func (s *TenantState) GetTurnThinking(threadID, turnID string) (string, bool) {
	text, _, ok := s.GetTurnThinkingDetail(threadID, turnID)
	return text, ok
}
