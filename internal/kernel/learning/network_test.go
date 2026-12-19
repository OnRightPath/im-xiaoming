package learning

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestNetworkViewsKeepEvidenceScoped(t *testing.T) {
	g := CourseGraph()
	schema := KnowledgeMention{ID: "s", Name: "沿路相乘", Scale: "schema", Source: "我", Statement: "求复合函数导数"}
	require.NoError(t, g.Apply(KnowledgeChange{Action: "mention", ID: "s", Mention: &schema}))
	r := KnowledgeRelation{ID: "p", Kind: "需要先理解", Network: "path", From: "s", To: "base:fields", Source: "我的理解顺序"}
	require.NoError(t, g.Apply(KnowledgeChange{Action: "relation", ID: "p", Relation: &r}))
	require.Empty(t, g.Personal().Guide("s", nil).Practice)
	require.NotContains(t, g.Domain().Relations, "p")
	n := KnowledgeNote{ID: "n", Kind: "reflection", Point: "s", Text: "我的私人疑问", Source: "我", Edge: "p"}
	note := KnowledgeChange{Action: "note", ID: "n", Note: &n}
	require.Error(t, g.Apply(note))
	n.Also = []string{"s", "base:fields"}
	require.Error(t, g.Apply(note))
	n.Also = []string{"base:fields"}
	require.NoError(t, g.Apply(note))
	require.Contains(t, g.Personal().Notes, "n")
	require.NotContains(t, g.Personal().Guide("s", nil).Prompt, n.Text)
	r.Network = ""
	require.NoError(t, g.Apply(KnowledgeChange{Action: "revise", ID: "p", Relation: &r}))
	require.Equal(t, "fields", g.Personal().Guide("s", nil).Practice)
	require.NoError(t, g.Apply(KnowledgeChange{Action: "withdraw", ID: "p"}))
	require.Empty(t, g.Personal().Notes)
	require.Empty(t, g.Personal().Guide("s", nil).Practice)
	schema.Scale = "unknown"
	require.Error(t, g.Apply(KnowledgeChange{Action: "revise", ID: "s", Mention: &schema}))
	require.Equal(t, "schema", g.Mentions["s"].Scale)
}

func TestSourceReferencesCannotSupplyResultsOrDoubleCount(t *testing.T) {
	g := CourseGraph()
	n := KnowledgeNote{ID: "x", Point: FirstPoint, Kind: "episode", Ref: "episode1", Result: "unaided"}
	apply := func() error { return g.Apply(KnowledgeChange{ID: n.ID, Action: "note", Note: &n}) }
	require.Error(t, apply())
	n.Result = ""
	require.NoError(t, apply())
	n.ID = "y"
	require.Error(t, apply())
	require.NoError(t, g.Apply(KnowledgeChange{ID: "x", Action: "withdraw"}))
	require.NoError(t, apply())
}

func TestExperienceLinksDoNotInferClaims(t *testing.T) {
	g := CourseGraph()
	task := KnowledgeNote{ID: "t", Kind: "task", Point: FirstPoint, Text: "我调试了一段代码", Source: "实验"}
	n := KnowledgeNote{ID: "n", Point: FirstPoint, Text: "我怀疑方向错了", Source: "我", Experiences: []string{"t"}}
	claim := KnowledgeChange{Action: "note", ID: "n", Note: &n}
	require.Error(t, g.Apply(claim))
	require.NoError(t, g.Apply(KnowledgeChange{Action: "note", ID: "t", Note: &task}))
	require.NoError(t, g.Apply(claim))
	require.Equal(t, []string{"t"}, g.Personal().Notes["n"].Experiences)
	n.ID = "c"
	n.Experiences = []string{"n"}
	require.Error(t, g.Apply(KnowledgeChange{Action: "note", ID: "c", Note: &n}))
	require.NoError(t, g.Apply(KnowledgeChange{Action: "withdraw", ID: "t"}))
	require.Empty(t, g.Personal().Notes["n"].Experiences)
	require.Equal(t, n.Text, g.Personal().Notes["n"].Text)
}
