package learning

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKnowledgeGraphPreservesMentionsAndReversibleMappings(t *testing.T) {
	changes := []KnowledgeChange{
		{Action: "mention", ID: "first", Mention: &KnowledgeMention{ID: "first", Name: "注意力区块", Statement: "一种待验证的观察", Source: "scratch:1"}},
		{Action: "mention", ID: "second", Mention: &KnowledgeMention{ID: "second", Name: "另一种说法", Statement: "可能类似", Source: "scratch:2"}},
		{Action: "mention", ID: "third", Mention: &KnowledgeMention{ID: "third", Name: "翻页", Statement: "图形变化", Source: "scratch:3"}},
		{Action: "relation", ID: "relation", Relation: &KnowledgeRelation{ID: "relation", From: "second", To: "third", Kind: "可能相关", Condition: "定义被隐藏时", Source: "scratch:2"}},
		{Action: "mapping", ID: "map", Mapping: &KnowledgeMapping{ID: "map", Left: "first", Right: "second", Reason: "本人认为是同一概念"}},
	}
	replay := func(changes []KnowledgeChange) *KnowledgeGraph {
		graph := NewKnowledgeGraph()
		for _, change := range changes {
			require.NoError(t, graph.Apply(change))
		}
		return graph
	}
	graph := replay(changes)
	require.Equal(t, []string{"first", "second"}, graph.Equivalents("first"))
	require.Equal(t, "second", graph.Related("first")[0].From)
	require.Equal(t, "scratch:2", graph.Related("first")[0].Source)
	require.Equal(t, "定义被隐藏时", graph.Related("first")[0].Condition)
	changes = append(changes, KnowledgeChange{Action: "withdraw", ID: "map"})
	graph = replay(changes)
	require.Equal(t, []string{"first"}, graph.Equivalents("first"))
	require.Empty(t, graph.Related("first"))
	require.Len(t, graph.Related("second"), 1)
	require.Equal(t, "另一种说法", graph.Mentions["second"].Name)
	left, err := json.Marshal(graph)
	require.NoError(t, err)
	right, err := json.Marshal(replay(changes))
	require.NoError(t, err)
	require.JSONEq(t, string(left), string(right))
	changes = append(changes, KnowledgeChange{Action: "withdraw", ID: "second"})
	graph = replay(changes)
	require.Empty(t, graph.Related("third"))
	require.Error(t, graph.Apply(KnowledgeChange{Action: "mapping", ID: "new", Mapping: &KnowledgeMapping{ID: "new", Left: "first", Right: "second", Reason: "已撤回"}}))
}

func TestCurriculumReferencesAndGrading(t *testing.T) {
	g := CourseGraph()
	require.NotEmpty(t, CatalogID())
	require.Len(t, g.Mentions, len(curriculum.Nodes))
	require.Len(t, g.Relations, len(curriculum.Edges))
	graded := 0
	for id, n := range g.Mentions {
		require.NotEmpty(t, n.Subject, id)
		require.NotEmpty(t, n.Chapter, id)
		require.NotEmpty(t, n.Statement, id)
		if exerciseFor(id) != "" {
			graded++
		}
	}
	require.Equal(t, 8, graded)
	require.Empty(t, exerciseFor(FirstPoint))
	for id, r := range g.Relations {
		require.Contains(t, g.Mentions, r.From, id)
		require.Contains(t, g.Mentions, r.To, id)
		require.NotEqual(t, r.From, r.To, id)
		require.NotEmpty(t, r.Kind, id)
	}
	for _, a := range Applications() {
		require.NotEmpty(t, a.Industry)
		require.NotEmpty(t, a.Task)
		require.NotEmpty(t, a.Points)
		for _, id := range a.Points {
			require.Contains(t, g.Mentions, id)
		}
	}
	require.Equal(t, "base:chain", g.Guide(FirstPoint, nil).Next)
}

func TestPrivateNoteAddsOnlyImmediateContext(t *testing.T) {
	g := CourseGraph()
	note := &KnowledgeNote{ID: "my-note", Point: "missing", Text: "我的疑问", Source: "白板"}
	change := KnowledgeChange{Action: "note", ID: note.ID, Note: note}
	require.Error(t, g.Apply(change))
	note.Point = FirstPoint
	require.NoError(t, g.Apply(change))
	require.Error(t, g.Apply(change))
	mine := g.Personal()
	require.Len(t, mine.Notes, 1)
	require.Equal(t, FirstPoint, mine.Focus(""))
	require.Equal(t, "微积分", mine.Mentions["base:chain"].Subject)
	require.Equal(t, "线性代数", mine.Mentions["base:transpose"].Subject)
	require.NotContains(t, mine.Mentions, "base:derivative")
	require.Empty(t, g.Domain().Notes)
	require.NotContains(t, mine.Guide(FirstPoint, nil).Prompt, note.Text)
	require.NoError(t, g.Apply(KnowledgeChange{Action: "withdraw", ID: note.ID}))
	require.Empty(t, g.Personal().Mentions)
	require.Contains(t, g.Domain().Mentions, FirstPoint)
}
