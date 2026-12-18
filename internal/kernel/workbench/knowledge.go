package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
)

type graphRequest struct {
	Workspace string                    `json:"workspaceId"`
	Focus     string                    `json:"focus"`
	Revision  uint64                    `json:"revision"`
	Change    *learning.KnowledgeChange `json:"change,omitempty"`
}

func validChange(c learning.KnowledgeChange) bool {
	if !safeIdentRe.MatchString(c.ID) {
		return false
	}
	switch c.Action {
	case "withdraw":
		return c.Mention == nil && c.Relation == nil && c.Mapping == nil
	case "mention":
		return c.Mention != nil && c.Relation == nil && c.Mapping == nil
	case "mapping":
		return c.Mapping != nil && c.Mention == nil && c.Relation == nil
	case "relation":
		r := c.Relation
		return c.Mention == nil && c.Mapping == nil && r != nil && r.From != r.To && slices.Contains([]string{"需要先理解", "可以类比", "反例", "有分歧", "可能相关", "支持", "修订自"}, r.Kind)
	}
	return false
}

func (s *Service) graphCommand(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p graphRequest
	if len(raw) > 64*1024 || decodePayload(raw, &p) != nil || p.Workspace == "" || p.Change != nil && !validChange(*p.Change) {
		return nil, policy.ErrInvalidInput
	}
	for tries := 0; tries < 8; tries++ {
		st, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			return nil, err
		}
		ws, seq, ok := st.PracticeScope(p.Workspace)
		if !ok {
			return nil, policy.ErrNotFound
		}
		if _, _, err = s.policy.AuthorizeWorkspacePath(tc, ws.Path, ""); err != nil {
			return nil, err
		}
		graph := learning.CourseGraph()
		rev, err := s.journal.ReplayKnowledge(tc.UserID, ws.ID, seq, func(raw json.RawMessage) error {
			var c learning.KnowledgeChange
			if err := json.Unmarshal(raw, &c); err != nil {
				return err
			}
			return graph.Apply(c)
		})
		if err != nil {
			return nil, err
		}
		if c := p.Change; c != nil {
			if rev != p.Revision {
				return nil, fmt.Errorf("%w: 图谱已更新，请刷新后核对", policy.ErrInvalidInput)
			}
			if err = graph.Apply(*c); err != nil {
				return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
			}
			ev, err := s.journal.AppendAtSeq(tc.UserID, seq, journal.BatchEvent{Kind: journal.EventLearnGraphRevised, WorkspaceID: ws.ID, Payload: c})
			if errors.Is(err, journal.ErrSequenceChanged) {
				continue
			}
			if err != nil {
				return nil, err
			}
			rev = ev.Seq
			seq = ev.Seq
		}
		active := graph.Active()
		if _, ok := active.Mentions[p.Focus]; !ok {
			p.Focus = learning.BasePrefix + "compose"
		}
		var history []learning.View
		for _, edge := range active.Related(p.Focus) {
			id := edge.To
			if edge.Kind != "需要先理解" || edge.From != p.Focus || !strings.HasPrefix(id, learning.BasePrefix) {
				continue
			}
			rows, err := s.journal.PracticeTimeline(tc.UserID, ws.ID, seq, strings.TrimPrefix(id, learning.BasePrefix), 1)
			if err != nil {
				return nil, err
			}
			views, err := practiceHistory(rows)
			if err != nil {
				return nil, err
			}
			history = append(history, views...)
		}
		return map[string]any{"seq": seq, "graph": active, "revision": rev, "route": active.Guide(p.Focus, history)}, nil
	}
	return nil, journal.ErrSequenceChanged
}
