package learning

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCourseLookupStaysWithinPublicBoard(t *testing.T) {
	query := LookupCourse(" 反向传播 ")
	require.Equal(t, LookupCourse(FirstPoint), query)
	require.NotNil(t, query.Board)
	require.Equal(t, FirstPoint, query.Board.Nodes[0].ID)
	require.Greater(t, len(LookupCourse("微积分").Matches), 1)
	require.Nil(t, LookupCourse("微积分").Board)
	require.Empty(t, LookupCourse("").Matches)
	require.Empty(t, LookupCourse("private-note-only").Matches)
	for _, n := range curriculum.Nodes {
		result := LookupCourse(n.ID)
		require.Equal(t, []KnowledgeMention{n}, result.Matches)
		b := result.Board
		if b == nil {
			continue
		}
		require.LessOrEqual(t, len(b.Nodes), 16)
		require.LessOrEqual(t, len(b.Edges), 32)
		ids := map[string]bool{}
		for _, p := range b.Nodes {
			require.False(t, ids[p.ID])
			ids[p.ID] = true
		}
		for _, e := range b.Edges {
			require.True(t, ids[e.From] && ids[e.To])
			require.True(t, e.From == n.ID || e.To == n.ID)
		}
	}
}
