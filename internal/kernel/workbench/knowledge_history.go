package workbench

import (
	"encoding/json"
	"time"

	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
)

// Store only the parent of a restore. A branch doesn't copy private data or
// authorizations from an older snapshot, and earlier versions stay reachable.
type graphVersion struct {
	Seq     uint64    `json:"seq"`
	At      time.Time `json:"at"`
	Count   int       `json:"count"`
	Restore *uint64   `json:"restore,omitempty"`
	edits   []learning.KnowledgeChange
}

type graphLog struct {
	versions []graphVersion
	index    map[uint64]int // 1-based. 0 is the empty workspace with the built-in course.
}

func (l *graphLog) read(seq uint64, at time.Time, raw json.RawMessage) error {
	v := graphVersion{Seq: seq, At: at}
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &v.edits); err != nil {
			return err
		}
	} else {
		var single struct {
			learning.KnowledgeChange
			Restore *uint64 `json:"restore"`
		}
		if err := json.Unmarshal(raw, &single); err != nil {
			return err
		}
		if single.Restore != nil {
			if *single.Restore != 0 && l.index[*single.Restore] == 0 {
				return policy.ErrInvalidInput
			}
			v.Restore = single.Restore
		} else {
			v.edits = []learning.KnowledgeChange{single.KnowledgeChange}
		}
	}
	v.Count = len(v.edits)
	if l.index == nil {
		l.index = make(map[uint64]int)
	}
	l.versions = append(l.versions, v)
	l.index[seq] = len(l.versions)
	return nil
}

func clearGraphReuse(g *learning.KnowledgeGraph) {
	for id, n := range g.Notes {
		if n.Reuse || n.Explain {
			n.Explain = false
			n.Reuse = false
			g.Notes[id] = n
		}
	}
}

func (l *graphLog) project(target *uint64) (*learning.KnowledgeGraph, error) {
	i := len(l.versions)
	if target != nil {
		i = l.index[*target]
		if i == 0 && *target != 0 {
			return nil, policy.ErrInvalidInput
		}
	}
	var path []int
	for i > 0 {
		i--
		path = append(path, i)
		if dest := l.versions[i].Restore; dest != nil {
			i = l.index[*dest]
		}
	}
	g := learning.CourseGraph()
	for j := len(path) - 1; j >= 0; j-- {
		v := l.versions[path[j]]
		if v.Restore != nil {
			clearGraphReuse(g)
			continue
		}
		for _, edit := range v.edits {
			if err := g.Apply(edit); err != nil {
				return nil, err
			}
		}
	}
	if target != nil {
		clearGraphReuse(g)
	}
	return g, nil
}
