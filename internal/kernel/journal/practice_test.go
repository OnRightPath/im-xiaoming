package journal

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPracticeHistoryAcrossPages(t *testing.T) {
	j := NewEngine(t.TempDir())
	defer j.Close()
	change := func(action, id string) uint64 {
		payload := map[string]any{"action": action, "id": id}
		if action == "save" {
			payload["record"] = map[string]string{"id": id}
			payload["fingerprint"] = "task-" + id
		}
		ev, err := j.AppendForUser(1, EventLearnPracticeChanged, "ws", "", "", "", payload)
		require.NoError(t, err)
		return ev.Seq
	}
	for i := range 34 {
		change("save", strconv.Itoa(i))
	}
	corrected := change("correct", "1")
	revoked := change("withdraw", "0")
	for _, test := range []struct {
		seq     uint64
		visible bool
	}{{corrected, true}, {revoked, false}} {
		seen, err := j.PracticeSeen(1, "ws", test.seq, "task-0")
		require.NoError(t, err)
		require.Equal(t, test.visible, seen)
		page, err := j.PracticePage(1, "ws", test.seq, 0, "", 32)
		require.NoError(t, err)
		require.Len(t, page, 32)
		older, err := j.PracticePage(1, "ws", test.seq, page[31].Seq, "", 32)
		require.NoError(t, err)
		require.Len(t, older, 2)
		require.True(t, older[0].Assisted)
		require.Equal(t, !test.visible, older[1].Withdrawn)
		require.Equal(t, test.visible, len(older[1].Record) > 0)
	}
	deleted, err := j.AppendForUser(1, EventWorkspaceDeleted, "ws", "", "", "", map[string]string{"id": "ws"})
	require.NoError(t, err)
	seen, err := j.PracticeSeen(1, "ws", deleted.Seq, "task-1")
	require.NoError(t, err)
	require.False(t, seen)
	page, err := j.PracticePage(1, "ws", deleted.Seq, 0, "", 32)
	require.NoError(t, err)
	require.Empty(t, page)
}

func TestPracticeGoalPageFiltersWithdrawalsBeforeLimit(t *testing.T) {
	j := NewEngine(t.TempDir())
	defer j.Close()
	appendFact := func(action, id, topic string) uint64 {
		fact := map[string]any{"action": action, "id": id}
		if action == "save" {
			fact["record"] = map[string]string{"id": id, "topic": topic}
		}
		ev, err := j.AppendForUser(1, EventLearnPracticeChanged, "ws", "", "", "", fact)
		require.NoError(t, err)
		return ev.Seq
	}
	appendFact("save", "old", "axes")
	appendFact("save", "new", "transfer")
	for index := range 35 {
		id := strconv.Itoa(index)
		appendFact("save", id, "axes")
		appendFact("withdraw", id, "")
	}
	seq, err := j.LatestSeq(1)
	require.NoError(t, err)
	rows, err := j.PracticeGoalPage(1, "ws", seq, []string{"axes", "transfer"}, 32)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "new", rows[0].ID)
	require.Equal(t, "old", rows[1].ID)
	rows, err = j.PracticeActivePage(1, "ws", seq, 0, 32)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "new", rows[0].ID)
}
