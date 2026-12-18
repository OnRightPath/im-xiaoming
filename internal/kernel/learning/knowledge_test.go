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
