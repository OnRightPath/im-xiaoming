package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

type Study struct {
	Sample  string   `json:"sample"`
	Stage   string   `json:"stage"`
	Tasks   []Task   `json:"tasks"`
	Roster  []Person `json:"roster"`
	Results []Result `json:"results"`
}

type Task struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

type Person struct {
	ID  string `json:"id"`
	Arm string `json:"arm"`
}

type Result struct {
	Person string `json:"person"`
	Task   string `json:"task"`
	First  string `json:"first"`
}

type group struct {
	Assigned     int        `json:"assigned"`
	Lost         int        `json:"noReturn"`
	Observed     int        `json:"peopleWithKnownOutcomes"`
	Planned      int        `json:"opportunities"`
	Independent  int        `json:"independentValid"`
	Wrong        int        `json:"wrong"`
	InvalidBasis int        `json:"invalidBasis"`
	Assisted     int        `json:"assisted"`
	Unknown      int        `json:"unknown"`
	Missing      int        `json:"missing"`
	Rate         *float64   `json:"observedMean"`
	Bounds       [2]float64 `json:"missingBounds"`
}

type contrast struct {
	Difference *float64   `json:"observedDifference"`
	Bounds     [2]float64 `json:"missingBounds"`
	Interval   [2]float64 `json:"conservative95"`
}

type endpoint struct {
	Groups    map[string]group    `json:"groups"`
	Contrasts map[string]contrast `json:"contrasts"`
}

type studyReport struct {
	Sample   string              `json:"sample"`
	Stage    string              `json:"stage"`
	Outcomes map[string]endpoint `json:"outcomes"`
}

func validID(id string) bool { return id != "" && id == strings.TrimSpace(id) }

func (s Study) summarize() (studyReport, error) {
	var out studyReport
	arms := []string{"A", "B", "C"}
	kinds := []string{"transfer", "counterexample"}
	switch s.Stage {
	case "teaching_d7":
	case "schedule_d30":
		arms = []string{"immediate", "fixed", "personalized"}
		kinds[1] = "retention"
	default:
		return out, errors.New("expected teaching_d7 or schedule_d30")
	}
	if s.Sample != "simulated" && s.Sample != "pilot" {
		return out, errors.New("mark sample as simulated or pilot")
	}
	tasks := map[string]string{}
	for i, t := range s.Tasks {
		if !validID(t.ID) || tasks[t.ID] != "" || !slices.Contains(kinds, t.Kind) {
			return out, fmt.Errorf("invalid or duplicate task at position %d", i+1)
		}
		tasks[t.ID] = t.Kind
	}
	people := map[string]map[string]string{}
	for i, p := range s.Roster {
		if !validID(p.ID) || people[p.ID] != nil || !slices.Contains(arms, p.Arm) {
			return out, fmt.Errorf("invalid or duplicate participant at position %d", i+1)
		}
		people[p.ID] = map[string]string{}
	}
	for i, r := range s.Results {
		v := people[r.Person]
		if v == nil || tasks[r.Task] == "" || v[r.Task] != "" ||
			!slices.Contains([]string{"independent_valid", "wrong", "invalid_basis", "assisted", "unknown"}, r.First) {
			return out, fmt.Errorf("unassigned, duplicate or invalid first result at position %d", i+1)
		}
		v[r.Task] = r.First
	}
	out = studyReport{s.Sample, s.Stage, map[string]endpoint{}}
	for _, kind := range kinds {
		var ids []string
		for _, t := range s.Tasks {
			if t.Kind == kind {
				ids = append(ids, t.ID)
			}
		}
		if len(ids) == 0 {
			return out, fmt.Errorf("no planned tasks for %s", kind)
		}
		e := endpoint{map[string]group{}, map[string]contrast{}}
		for i, arm := range arms {
			g := summarizeGroup(s.Roster, arm, ids, people)
			if g.Assigned == 0 {
				return out, fmt.Errorf("no assigned participants for %s", arm)
			}
			e.Groups[arm] = g
			if i > 0 {
				prev := arms[i-1]
				e.Contrasts[arm+"-"+prev] = difference(g, e.Groups[prev])
			}
		}
		out.Outcomes[kind] = e
	}
	return out, nil
}

// Endpoint bounds assign every absent or ungradable result first 0, then 1.
// The radius uses independent bounded person-level scores, never the task count.
func difference(a, b group) contrast {
	c := contrast{Bounds: [2]float64{a.Bounds[0] - b.Bounds[1], a.Bounds[1] - b.Bounds[0]}}
	if a.Rate != nil && b.Rate != nil {
		d := *a.Rate - *b.Rate
		c.Difference = &d
	}
	r := math.Sqrt(math.Log(2/0.05) / 2 * (1/float64(a.Assigned) + 1/float64(b.Assigned)))
	c.Interval = [2]float64{max(-1, c.Bounds[0]-r), min(1, c.Bounds[1]+r)}
	return c
}

func summarizeGroup(roster []Person, arm string, tasks []string, results map[string]map[string]string) group {
	var g group
	var sum float64
	for _, p := range roster {
		if p.Arm != arm {
			continue
		}
		g.Assigned++
		hits, known, absent := 0, 0, 0
		for _, id := range tasks {
			switch results[p.ID][id] {
			case "independent_valid":
				g.Independent++
				hits++
			case "wrong":
				g.Wrong++
			case "invalid_basis":
				g.InvalidBasis++
			case "assisted":
				g.Assisted++
			case "unknown":
				g.Unknown++
				continue
			case "":
				g.Missing++
				absent++
				continue
			}
			known++
		}
		if absent == len(tasks) {
			g.Lost++
		}
		if known > 0 {
			g.Observed++
			sum += float64(hits) / float64(known)
		}
	}
	if g.Observed > 0 {
		mean := sum / float64(g.Observed)
		g.Rate = &mean
	}
	// All participants were assigned the same task list.
	g.Planned = g.Assigned * len(tasks)
	if g.Planned > 0 {
		g.Bounds = [2]float64{float64(g.Independent) / float64(g.Planned), float64(g.Independent+g.Missing+g.Unknown) / float64(g.Planned)}
	}
	return g
}
