package projection

import (
	"context"
	"log/slog"
	"sort"
)

type SearchDocument struct {
	Thread, ID, Text     string
	Revision             uint64
	Streaming, LocalOnly bool
}

// SearchChanges snapshots only changed visible messages. On deletion the
// index also needs to reconcile IDs, never the unchanged message bodies.
type SearchChanges struct {
	Seq     uint64
	LiveIDs map[string]bool
	turns   []*TurnView
	history textHistory
}

func (s *TenantState) SearchSince(after uint64) SearchChanges {
	s.mu.RLock()
	defer s.mu.RUnlock()
	changes := SearchChanges{Seq: s.LastSeq, history: s.history}
	if after == s.LastSeq {
		return changes
	}
	if after > s.LastSeq {
		after = 0
	}
	if after == 0 || s.lastRemoval > after {
		changes.LiveIDs = make(map[string]bool, len(s.turnByID))
	}
	for id, t := range s.turnByID {
		if s.Threads[t.ThreadID] == nil || s.Threads[t.ThreadID].ScheduledJobID != "" {
			continue
		}
		if changes.LiveIDs != nil {
			changes.LiveIDs[id] = true
		}
		if t.Revision <= after {
			continue
		}
		cp := &TurnView{ThreadID: t.ThreadID, ID: t.ID, Revision: t.Revision, Role: t.Role, Status: t.Status, Content: t.Content, TextSource: t.TextSource}
		for _, b := range t.Blocks {
			if b.Kind == "text" {
				cp.Blocks = append(cp.Blocks, b)
			}
		}
		changes.turns = append(changes.turns, cp)
	}
	return changes
}

func (c SearchChanges) Visit(ctx context.Context, visit func(SearchDocument) error) error {
	page := TimelinePage{Seq: c.Seq, history: c.history}
	var visitErr error
	err := page.VisitText(ctx, c.turns, func(t *TurnView) bool {
		visitErr = visit(SearchDocument{Thread: t.ThreadID, ID: t.ID, Text: t.Content, Revision: t.Revision, Streaming: t.Status == "streaming"})
		return visitErr == nil
	})
	if err != nil {
		return err
	}
	return visitErr
}

// Check the current message and its entire round before any cloud use.
// A cached document cannot grant itself permission.
func (s *TenantState) SearchCurrent(thread, id string, revision uint64, cloud bool) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t := s.turnByID[id]
	if t == nil || t.ThreadID != thread || s.Threads[thread] == nil || s.Threads[thread].ScheduledJobID != "" || t.Revision != revision {
		return false
	}
	if !cloud {
		return true
	}
	if t.Status == "streaming" {
		return false
	}
	list := s.Turns[thread]
	start := sort.Search(len(list), func(i int) bool { return list[i].CreatedSeq >= t.CreatedSeq })
	if start == len(list) || list[start].ID != id {
		return false
	}
	end := start + 1
	for start > 0 && list[start].Role != "user" {
		start--
	}
	for end < len(list) && list[end].Role != "user" {
		end++
	}
	return roundTargets(list[start:end]).Native()
}

func (s *TenantState) SearchDocuments() ([]SearchDocument, uint64) {
	c := s.SearchSince(0)
	var docs []SearchDocument
	err := c.Visit(context.Background(), func(d SearchDocument) error {
		if d.Text != "" {
			d.LocalOnly = !s.SearchCurrent(d.Thread, d.ID, d.Revision, true)
			docs = append(docs, d)
		}
		return nil
	})
	if err != nil {
		slog.Error("read search documents", "err", err)
		return nil, 0
	}
	return docs, c.Seq
}
