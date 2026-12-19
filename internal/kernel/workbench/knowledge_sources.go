package workbench

import (
	"cmp"
	"slices"
	"time"

	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
)

// This is a read-only pick list. Only kind, reference and chosen endpoints
// are stored in a graph revision. Help and results always come from the host.
type graphSource struct {
	Kind   string    `json:"kind"`
	Ref    string    `json:"ref"`
	Point  string    `json:"point,omitempty"`
	Text   string    `json:"text"`
	Method string    `json:"method,omitempty"`
	Result string    `json:"result"`
	At     time.Time `json:"at"`
}

func fromPractice(v learning.View) graphSource {
	src := graphSource{Kind: "practice", Ref: v.Task.ID, Point: learning.BasePrefix + v.Task.Topic, Text: v.Task.Title, Result: v.Judgement}
	var methods []string
	for _, o := range v.Steps {
		if o.Kind == "submit" && src.At.IsZero() {
			src.At = o.At
		}
		switch o.Kind {
		case "hint", "example", "reveal", "ask":
			if !slices.Contains(methods, o.Kind) {
				methods = append(methods, o.Kind)
			}
		}
	}
	if src.At.IsZero() && len(v.Steps) > 0 {
		src.At = v.Steps[0].At
	}
	if len(methods) == 1 {
		src.Method = methods[0]
	} else if len(methods) > 1 {
		src.Method = "mixed"
	}
	return src
}

func fromEpisode(e learning.Episode) graphSource {
	return graphSource{Kind: "episode", Ref: e.ID, Text: cmp.Or(e.Topic, "真实任务"), At: e.Created, Result: e.Attribution(), Method: e.Method}
}

func (s *Service) graphMaterials(user int64, ws string, seq, before uint64) (map[string]any, error) {
	const size = 32
	// Both streams use the tenant journal sequence so a single cursor suffices.
	rows, err := s.journal.PracticeActivePage(user, ws, seq, before, size+1)
	if err != nil {
		return nil, err
	}
	episodes, err := s.journal.EpisodePage(user, ws, seq, before, "", size+1)
	if err != nil {
		return nil, err
	}
	list := []graphSource{}
	var cursor uint64
	for len(list) < size && len(rows)+len(episodes) > 0 {
		if len(episodes) == 0 || len(rows) > 0 && rows[0].Seq > episodes[0].Seq {
			cursor = rows[0].Seq
			views, err := practiceHistory(rows[:1])
			if err != nil {
				return nil, err
			}
			rows = rows[1:]
			if len(views) > 0 {
				list = append(list, fromPractice(views[0]))
			}
		} else {
			cursor = episodes[0].Seq
			e, err := episodeFrom(episodes[0])
			if err != nil {
				return nil, err
			}
			episodes = episodes[1:]
			list = append(list, fromEpisode(e))
		}
	}
	if len(rows)+len(episodes) == 0 {
		cursor = 0
	}
	return map[string]any{"materials": list, "before": cursor, "seq": seq}, nil
}

// Resolve only confirmed links. A retired rubric or withdrawn source must
// disappear even in a history preview. Newly submitted invalid links fail.
func (s *Service) graphEvidence(user int64, ws string, seq uint64, g *learning.KnowledgeGraph, edits []learning.KnowledgeChange) (map[string]string, []learning.View, error) {
	changed := map[string]bool{}
	for _, c := range edits {
		if c.Action == "note" || c.Action == "reuse" {
			changed[c.ID] = true
		}
	}
	evidence := map[string]string{}
	latest := map[string]graphSource{}
	var history []learning.View
	for id, n := range g.Notes {
		if n.Ref == "" || !g.NoteVisible(n) {
			continue
		}
		var src graphSource
		switch n.Kind {
		case "practice":
			rows, err := s.journal.PracticePage(user, ws, seq, 0, n.Ref, 1)
			if err != nil {
				return nil, nil, err
			}
			views, err := practiceHistory(rows)
			if err != nil {
				return nil, nil, err
			}
			if len(views) > 0 {
				src = fromPractice(views[0])
				if src.Point != n.Point {
					return nil, nil, policy.ErrInvalidInput
				}
				if n.Reuse {
					history = append(history, views[0])
				}
				if prev, ok := latest[n.Point]; !ok || src.At.After(prev.At) || (src.At.Equal(prev.At) && src.Ref > prev.Ref) {
					latest[n.Point] = src
					evidence[n.Point] = src.Result
				}
			}
		case "episode":
			e, err := s.savedEpisode(user, ws, seq, n.Ref)
			if err != nil {
				return nil, nil, err
			}
			if e != nil {
				src = fromEpisode(*e)
			}
		}
		if src.Ref == "" {
			if changed[id] {
				return nil, nil, policy.ErrInvalidInput
			}
			delete(g.Notes, id)
			continue
		}
		n.Text, n.Method, n.Result = src.Text, src.Method, src.Result
		n.Source = src.At.UTC().Format("2006-01-02 15:04 UTC")
		g.Notes[id] = n
	}
	// Reject a new reference if its original source disappeared during review.
	for _, c := range edits {
		if c.Note == nil {
			continue
		}
		if !g.NoteVisible(*c.Note) {
			return nil, nil, policy.ErrInvalidInput
		}
		for _, id := range c.Note.Experiences {
			if !g.HasExperience(id) {
				return nil, nil, policy.ErrInvalidInput
			}
		}
	}
	slices.SortFunc(history, func(a, b learning.View) int {
		return cmp.Or(fromPractice(b).At.Compare(fromPractice(a).At), cmp.Compare(b.Task.ID, a.Task.ID))
	})
	return evidence, history, nil
}
