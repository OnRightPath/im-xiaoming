package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

func teachingService(t *testing.T) (*Service, *tenant.Context) {
	root := t.TempDir()
	j := journal.NewEngine(root)
	t.Cleanup(func() { j.Close() })
	proj := projection.NewEngine(j)
	t.Cleanup(func() { proj.Close() })
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: root}
	for _, id := range []string{"ws", "elsewhere"} {
		_, err := j.Append(tc, journal.EventWorkspaceRegistered, id, "", "", "", map[string]string{"id": id, "path": root})
		require.NoError(t, err)
	}
	return NewService(config.Default(), nil, j, proj, nil, policy.NewGate(proj), nil, nil), tc
}

func TestTeacherChangesRecommendationAfterDelayedOutcomes(t *testing.T) {
	s, tc := teachingService(t)
	when := time.Now().UTC().Add(-20 * 24 * time.Hour)
	s.practiceClock = func() time.Time { return when }
	n := 0
	call := func(req practiceRequest) learning.View {
		n++
		req.Operation = fmt.Sprintf("op%d", n)
		req.Workspace = "ws"
		raw, _ := json.Marshal(req)
		res, err := s.Dispatch(context.Background(), tc, "learn.practice", raw)
		require.NoError(t, err)
		v, _ := res["practice"].(learning.View)
		return v
	}
	lesson := func(method string, correct bool) learning.View {
		when = when.Add(time.Minute)
		v := call(practiceRequest{Action: "start", Topic: "fields"})
		id := v.Task.ID
		solution := fmt.Sprint(strings.Count(v.Task.Context, "，") + 1)
		answer := "1"
		if correct {
			answer = solution
		}
		v = call(practiceRequest{Action: "submit", ID: id, Value: answer})
		require.False(t, v.Repeat)
		if method == "observe" {
			return v
		}
		if method != "" {
			v = call(practiceRequest{Action: method, ID: id})
			require.NotEmpty(t, v.Steps[1].Text)
			v = call(practiceRequest{Action: "submit", ID: id, Value: solution})
			require.True(t, v.Steps[2].Assisted)
		}
		call(practiceRequest{Action: "save", ID: id, LastStep: v.Steps[len(v.Steps)-1].ID})
		return v
	}
	var last string
	for _, method := range []string{"hint", "example", "hint", "example"} {
		lesson(method, false)
		when = when.Add(25 * time.Hour)
		last = lesson("", method == "example").Task.ID
	}
	coached := lesson("observe", false).Coaching
	require.NotNil(t, coached)
	require.Equal(t, "example", coached.Method)
	require.Equal(t, learning.Comparison{Method: "example", Trials: 2, Independent: 2, Steps: 2}, coached.Comparisons[2])
	require.Equal(t, 2, coached.Comparisons[1].Trials)
	call(practiceRequest{Action: "correct", ID: last})
	require.Equal(t, "hint", lesson("observe", false).Coaching.Method)
	call(practiceRequest{Action: "withdraw", ID: last})
	require.Equal(t, 1, lesson("observe", false).Coaching.Comparisons[2].Trials)
}

func TestKnowledgeRoutePersistsAndReversesWithoutGrantingEvidence(t *testing.T) {
	s, tc := teachingService(t)
	var revision uint64
	var active *learning.KnowledgeGraph
	graph := func(focus string, c *learning.KnowledgeChange) learning.Route {
		raw, _ := json.Marshal(graphRequest{Workspace: "ws", Focus: focus, Revision: revision, Change: c})
		result, err := s.Dispatch(context.Background(), tc, "learn.graph", raw)
		require.NoError(t, err)
		revision = result["revision"].(uint64)
		active = result["graph"].(*learning.KnowledgeGraph)
		return result["route"].(learning.Route)
	}
	require.Empty(t, graph("base:compose", nil))
	require.Empty(t, active.Mentions)
	require.Empty(t, active.Relations)
	for _, id := range []string{"first", "second", "third"} {
		graph(id, &learning.KnowledgeChange{Action: "mention", ID: id, Mention: &learning.KnowledgeMention{ID: id, Name: id, Statement: "待证实", Source: "我的观察"}})
	}
	require.Equal(t, "first", graph("", nil).Focus)
	require.Len(t, active.Mentions, 3)
	r := graph("first", &learning.KnowledgeChange{Action: "relation", ID: "pre", Relation: &learning.KnowledgeRelation{ID: "pre", From: "first", To: "base:axes", Kind: "需要先理解", Source: "项目约定"}})
	require.Equal(t, "axes", r.Practice)
	require.Contains(t, active.Mentions, "base:axes")
	require.Len(t, active.Mentions, 4)
	require.Len(t, active.Relations, 1)
	graph("second", &learning.KnowledgeChange{Action: "relation", ID: "conflict", Relation: &learning.KnowledgeRelation{ID: "conflict", From: "second", To: "third", Kind: "反例", Condition: "翻页后", Source: "观察"}})
	r = graph("first", &learning.KnowledgeChange{Action: "mapping", ID: "join", Mapping: &learning.KnowledgeMapping{ID: "join", Left: "first", Right: "second", Reason: "同一对象"}})
	require.Equal(t, "辨析", r.Method)
	require.Empty(t, r.Practice)
	require.Contains(t, r.Prompt, "翻页后")
	require.Equal(t, r, graph("first", nil))
	r = graph("first", &learning.KnowledgeChange{Action: "withdraw", ID: "join"})
	require.Equal(t, "axes", r.Practice)
	require.NotContains(t, r.Prompt, "翻页后")
	graph("base:axes", &learning.KnowledgeChange{Action: "withdraw", ID: "pre"})
	require.NotContains(t, active.Mentions, "base:axes")
	graph("", &learning.KnowledgeChange{Action: "mapping", ID: "alias", Mapping: &learning.KnowledgeMapping{ID: "alias", Left: "first", Right: "base:compose", Reason: "历史关联"}})
	require.Contains(t, active.Mentions, "base:compose")
	require.Len(t, active.Relations, 1)
	graph("", &learning.KnowledgeChange{Action: "withdraw", ID: "first"})
	require.NotContains(t, active.Mentions, "base:compose")
	raw, _ := json.Marshal(graphRequest{Workspace: "elsewhere", Focus: "first"})
	result, err := s.graphCommand(tc, raw)
	require.NoError(t, err)
	require.Empty(t, result["graph"].(*learning.KnowledgeGraph).Mentions)
	rows, err := s.journal.PracticeActivePage(tc.UserID, "ws", revision, 0, 32)
	require.NoError(t, err)
	require.Empty(t, rows)
}
