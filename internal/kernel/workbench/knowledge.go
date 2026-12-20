package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
)

type graphRequest struct {
	PracticeRef string  `json:"practiceRef,omitempty"`
	ReviewedAt  uint64  `json:"reviewedAt,omitempty"`
	Confirmed   bool    `json:"confirmed"`
	Materials   bool    `json:"materials"`
	Before      uint64  `json:"before"`
	Restore     *uint64 `json:"restore"`
	Preview     bool    `json:"preview"`

	Auto      bool                       `json:"auto"`
	Domain    bool                       `json:"domain"`
	Changes   []learning.KnowledgeChange `json:"changes,omitempty"`
	Workspace string                     `json:"workspaceId"`
	Focus     string                     `json:"focus"`
	Revision  uint64                     `json:"revision"`
	Change    *learning.KnowledgeChange  `json:"change,omitempty"`
}

func validChange(c learning.KnowledgeChange) bool {
	if !safeIdentRe.MatchString(c.ID) {
		return false
	}
	values := 0
	for _, has := range []bool{c.Mention != nil, c.Relation != nil, c.Mapping != nil, c.Note != nil, c.Allow != nil} {
		if has {
			values++
		}
	}
	if c.Action == "withdraw" {
		return values == 0
	}
	if values != 1 {
		return false
	}
	switch {
	case c.Allow != nil:
		return c.Action == "reuse" || c.Action == "explain"
	case c.Mapping != nil:
		return c.Action == "mapping"
	case c.Mention != nil:
		return c.Action == "mention" || c.Action == "revise"
	case c.Note != nil:
		return (c.Action == "note" || c.Action == "revise") && (c.Note.Ref == "" || safeIdentRe.MatchString(c.Note.Ref))
	default:
		r := c.Relation
		return (c.Action == "relation" || c.Action == "revise") && r != nil && r.From != r.To && r.Kind != "同指" && r.Kind != "" && r.Kind == strings.TrimSpace(r.Kind) && utf8.RuneCountInString(r.Kind) <= 24 && strings.IndexFunc(r.Kind, unicode.IsControl) < 0
	}
}

func (s *Service) graphCommand(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	var p graphRequest
	if len(raw) > 256*1024 || decodePayload(raw, &p) != nil || p.Workspace == "" || len(p.Changes) > 292 || p.Change != nil && len(p.Changes) > 0 {
		return nil, policy.ErrInvalidInput
	}
	if p.Change != nil {
		p.Changes = []learning.KnowledgeChange{*p.Change}
	}
	changing := len(p.Changes) > 0 || p.Restore != nil
	if p.PracticeRef != "" && (changing || p.Materials || !safeIdentRe.MatchString(p.PracticeRef)) {
		return nil, policy.ErrInvalidInput
	}
	if (changing && p.Confirmed == p.Preview) || (p.Materials && changing) || (p.Preview && p.Restore == nil) || (p.Restore != nil && len(p.Changes) > 0) {
		return nil, policy.ErrInvalidInput
	}
	for _, c := range p.Changes {
		// The learner must have reviewed an existing practice link before
		// granting permission. Revoking permission needs no prior snapshot.
		if c.Action == "explain" && (len(p.Changes) != 1 || c.Allow != nil && *c.Allow && p.ReviewedAt == 0) {
			return nil, policy.ErrInvalidInput
		}
		if !validChange(c) {
			return nil, policy.ErrInvalidInput
		}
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
		if p.ReviewedAt > seq || p.ReviewedAt != 0 && p.ReviewedAt < p.Revision {
			return nil, policy.ErrInvalidInput
		}
		if p.Materials {
			return s.graphMaterials(tc.UserID, ws.ID, seq, p.Before)
		}
		var candidate *graphSource
		if p.PracticeRef != "" {
			view, err := s.savedPractice(tc.UserID, ws.ID, seq, p.PracticeRef)
			if err != nil {
				return nil, err
			}
			if view == nil {
				return nil, policy.ErrNotFound
			}
			src := fromPractice(*view)
			candidate = &src
		}
		var log graphLog
		rev, err := s.journal.ReplayKnowledge(tc.UserID, ws.ID, seq, log.read)
		if err != nil {
			return nil, err
		}
		if changing && rev != p.Revision {
			return nil, fmt.Errorf("%w: 图谱已更新，请刷新后核对", policy.ErrInvalidInput)
		}
		graph, err := log.project(p.Restore)
		if err != nil {
			return nil, err
		}
		for _, c := range p.Changes {
			if err = graph.Apply(c); err != nil {
				return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
			}
		}
		evidence, history, err := s.graphEvidence(tc.UserID, ws.ID, seq, graph, p.Changes, p.ReviewedAt)
		if err != nil {
			return nil, err
		}
		if changing && p.Confirmed {
			var payload any = p.Changes
			if p.Restore != nil {
				payload = map[string]uint64{"restore": *p.Restore}
			}
			ev, err := s.journal.AppendAtSeq(tc.UserID, seq, journal.BatchEvent{Kind: journal.EventLearnGraphRevised, WorkspaceID: ws.ID, Payload: payload})
			if errors.Is(err, journal.ErrSequenceChanged) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if err := log.read(ev.Seq, ev.Timestamp, ev.Payload); err != nil {
				return nil, err
			}
			rev = ev.Seq
			seq = ev.Seq
		}
		personal, domain := graph.Personal(), graph.Domain()
		contrasts := map[string]string{}
		for id := range domain.Mentions {
			if topic, ok := learning.TopicByID(strings.TrimPrefix(id, learning.BasePrefix)); ok && strings.HasPrefix(id, learning.BasePrefix) {
				contrasts[id] = topic.Contrast
			}
		}
		active := personal
		showDomain := p.Domain || (p.Auto && len(personal.Mentions) == 0)
		if showDomain {
			active = domain
			if p.Focus == "" {
				p.Focus = learning.FirstPoint
			}
		}
		focus := active.Focus(p.Focus)
		return map[string]any{"seq": seq, "revision": rev, "graph": personal, "domain": domain,
			"versions": log.versions, "catalog": learning.CatalogID(), "applications": learning.Applications(),
			"showDomain": showDomain, "evidence": evidence, "contrasts": contrasts, "route": active.Guide(focus, history.practice),
			"lesson": graph.PlanLesson(focus, history.explain, nil), "candidate": candidate}, nil
	}
	return nil, journal.ErrSequenceChanged
}
