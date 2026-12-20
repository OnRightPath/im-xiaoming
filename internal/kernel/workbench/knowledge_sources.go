package workbench

import (
	"cmp"
	"slices"
	"strings"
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

// Keep the two permissions independent. Displaying a result grants neither.
type graphHistory struct {
	practice []learning.View
	explain  []learning.View
}

func (s *Service) savedPractice(user int64, ws string, seq uint64, id string) (*learning.View, error) {
	rows, err := s.journal.PracticePage(user, ws, seq, 0, id, 1)
	if err != nil {
		return nil, err
	}
	views, err := practiceHistory(rows)
	if err != nil || len(views) == 0 {
		return nil, err
	}
	return &views[0], nil
}

// Resolve only confirmed links. A retired rubric or withdrawn source must
// disappear even in a history preview. Newly submitted invalid links fail.
func (s *Service) graphEvidence(user int64, ws string, seq uint64, g *learning.KnowledgeGraph, edits []learning.KnowledgeChange, reviewedAt uint64) (map[string]string, *graphHistory, error) {
	changed := map[string]bool{}
	for _, c := range edits {
		if c.Action == "note" || c.Action == "reuse" || c.Action == "explain" {
			changed[c.ID] = true
		}
	}
	evidence := map[string]string{}
	latest := map[string]graphSource{}
	history := &graphHistory{}
	for id, n := range g.Notes {
		if n.Ref == "" || !g.NoteVisible(n) {
			continue
		}
		var src graphSource
		switch n.Kind {
		case "practice":
			view, err := s.savedPractice(user, ws, seq, n.Ref)
			if err != nil {
				return nil, nil, err
			}
			if view != nil {
				// A correction need not change the graph revision. Compare the
				// reviewed source at its own snapshot before accepting the edit.
				if changed[id] && reviewedAt != 0 && reviewedAt != seq {
					prev, err := s.savedPractice(user, ws, reviewedAt, n.Ref)
					if err != nil {
						return nil, nil, err
					}
					if prev == nil || !slices.Equal(prev.Steps, view.Steps) {
						return nil, nil, policy.ErrInvalidInput
					}
				}
				src = fromPractice(*view)
				if src.Point != n.Point {
					return nil, nil, policy.ErrInvalidInput
				}
				if n.Reuse {
					history.practice = append(history.practice, *view)
				}
				if n.Explain {
					history.explain = append(history.explain, *view)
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
	slices.SortFunc(history.practice, func(a, b learning.View) int {
		return cmp.Or(fromPractice(b).At.Compare(fromPractice(a).At), cmp.Compare(b.Task.ID, a.Task.ID))
	})
	return evidence, history, nil
}

// Resolve the selected attempt on demand. A temporary answer is local to
// this request and a saved answer is read again after any correction.
func (s *Service) practiceLesson(user int64, ws string, seq uint64, p practiceRequest, item *temporaryPractice) (map[string]any, error) {
	if !safeIdentRe.MatchString(p.ID) || p.LastStep == "" {
		return nil, policy.ErrInvalidInput
	}
	var view *learning.View
	var err error
	if item != nil && !item.saved {
		v, e := learning.Assess(item.record)
		if e != nil {
			return nil, e
		}
		view = &v
	} else {
		view, err = s.savedPractice(user, ws, seq, p.ID)
		if err != nil {
			return nil, err
		}
	}
	if view == nil {
		return nil, policy.ErrNotFound
	}
	if !view.Submitted() || view.Steps[len(view.Steps)-1].ID != p.LastStep {
		return nil, policy.ErrInvalidInput
	}
	var log graphLog
	if _, err = s.journal.ReplayKnowledge(user, ws, seq, log.read); err != nil {
		return nil, err
	}
	graph, err := log.project(nil)
	if err != nil {
		return nil, err
	}
	goal, _ := learning.TopicByID(view.Task.Topic)
	var history []learning.View
	for _, n := range graph.Notes {
		if !n.Explain || n.Kind != "practice" || n.Ref == p.ID || !graph.NoteVisible(n) {
			continue
		}
		topic, ok := strings.CutPrefix(n.Point, learning.BasePrefix)
		if !ok || topic != goal.ID && !slices.Contains(goal.Prerequisites, topic) {
			continue
		}
		v, err := s.savedPractice(user, ws, seq, n.Ref)
		if err != nil {
			return nil, err
		}
		if v != nil && v.Task.Topic == topic {
			history = append(history, *v)
		}
	}
	plan := graph.PlanLesson(learning.BasePrefix+goal.ID, history, view)
	return map[string]any{"seq": seq, "lesson": plan}, nil
}
