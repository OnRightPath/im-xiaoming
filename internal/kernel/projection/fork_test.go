package projection

import (
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
)

func TestForkFreezesStreamingPrefixAcrossSearchDeletionAndRestart(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := NewEngine(j)
	defer p.Close()
	st, err := p.StateFor(1)
	require.NoError(t, err)
	add := func(kind journal.EventKind, thread, id string, payload any) journal.Event {
		t.Helper()
		ev, err := j.AppendForUser(1, kind, "ws", thread, id, "agent", payload)
		require.NoError(t, err)
		return ev
	}
	fork := func(id, parent, last string, exclude bool) journal.Event {
		t.Helper()
		th, n, seq := st.ForkPoint(parent, last, exclude)
		require.NotNil(t, th)
		require.GreaterOrEqual(t, n, 0)
		ev, err := j.AppendAtSeq(1, seq, journal.BatchEvent{
			Kind: journal.EventThreadForked, ThreadID: id, WorkspaceID: "ws",
			Payload: ThreadFork{ThreadView: ThreadView{ID: id, ParentThreadID: parent, ForkedFromTurnID: last}, CopiedTurns: n},
		})
		require.NoError(t, err)
		return ev
	}

	add(journal.EventThreadCreated, "src", "", ThreadView{ID: "src"})
	add(journal.EventTurnUserMessage, "src", "u", UserMessage{Content: "question"})
	add(journal.EventTurnStarted, "src", "a", nil)
	add(journal.EventTurnThoughtDelta, "src", "a", map[string]string{"text": "thought"})
	add(journal.EventTurnTextDelta, "src", "a", map[string]string{"text": "first"})
	add(journal.EventTurnPermissionAsked, "src", "a", PermissionView{RequestID: "approve", Kind: "project.export"})
	add(journal.EventTurnTextDelta, "src", "a", map[string]string{"text": "second"})
	first := fork("branch", "src", "a", false)
	add(journal.EventTurnTextDelta, "src", "a", map[string]string{"text": " later"})
	add(journal.EventTurnCompleted, "src", "a", nil)
	add(journal.EventTurnUserMessage, "src", "edit", UserMessage{Content: "replace this"})
	fork("edited", "src", "edit", true)
	fork("nested", "branch", "", false)
	require.Len(t, st.SearchSince(first.Seq-1).turns, 8)
	docs, _ := st.SearchDocuments()
	require.Len(t, docs, 9)
	for _, d := range docs {
		if d.Text == "question" || d.Text == "replace this" {
			continue
		}
		require.True(t, d.LocalOnly)
		if d.Thread == "src" || d.Thread == "edited" {
			require.Equal(t, "first\n\nsecond later", d.Text)
		} else {
			require.Equal(t, "first\n\nsecond", d.Text)
		}
	}

	add(journal.EventThreadDeleted, "src", "", nil)
	add(journal.EventThreadDeleted, "branch", "", nil)
	add(journal.EventTurnUserMessage, "nested", "next", UserMessage{Content: "follow up"})
	check := func(st *TenantState) {
		t.Helper()
		page, err := st.ReadTimeline(t.Context(), "nested", TimelineOptions{Limit: 1})
		require.NoError(t, err)
		require.True(t, page.HasMore)
		require.Equal(t, "next", page.Turns[0].ID)
		older, err := st.ReadTimeline(t.Context(), "nested", TimelineOptions{Before: page.Before})
		require.NoError(t, err)
		require.Len(t, older.Turns, 2)
		reply := older.Turns[1]
		require.Equal(t, "first\n\nsecond", reply.Content)
		require.Equal(t, "thought", reply.Thinking)
		require.Equal(t, "cancelled", reply.Status)
		require.Empty(t, reply.Permissions)
		require.NotEqual(t, "a", reply.ID)
		require.Equal(t, "nested", reply.ThreadID)
		require.False(t, st.SearchCurrent("nested", reply.ID, reply.Revision, true))
	}
	check(st)
	p.Close()
	_, raw, found, err := j.LoadCheckpoint(1, checkpointSchemaVersion)
	require.NoError(t, err)
	require.True(t, found)
	require.NotContains(t, string(raw), `"text":"first"`)
	restarted := NewEngine(j)
	defer restarted.Close()
	st, err = restarted.StateFor(1)
	require.NoError(t, err)
	check(st)
}
