package projection

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
)

func TestStreamingCheckpointContinuesWithoutOverwritingReaders(t *testing.T) {
	state := newTenantState()
	state.Threads["th"] = &ThreadView{ID: "th"}
	turn := &TurnView{ID: "a", ThreadID: "th", Role: "assistant", Status: "streaming", CreatedSeq: 1, Revision: 2}
	state.Turns["th"] = []*TurnView{turn}
	state.turnByID["a"] = turn
	state.LastSeq = 2
	turn.appendDelta("text", 2, "hello")
	initial, _ := state.ThreadTimeline("th")
	seq, raw, err := state.marshalCheckpoint()
	require.NoError(t, err)
	loaded, err := decodeValidatedCheckpoint(raw, seq, seq)
	require.NoError(t, err)
	for _, s := range []*TenantState{state, loaded} {
		reply := s.turnByID["a"]
		reply.appendDelta("text", 3, " world")
		reply.appendDelta("thought", 4, "hidden")
		reply.appendDelta("text", 5, "\n")
		reply.appendDelta("text", 6, "\nanswer")
		turns, _ := s.ThreadTimeline("th")
		require.Equal(t, "hello world\n\n\nanswer", turns[0].Content)
		require.Equal(t, "hidden", turns[0].Thinking)
		docs, _ := s.SearchDocuments()
		require.Len(t, docs, 1)
		require.Equal(t, turns[0].Content, docs[0].Text)
		require.True(t, docs[0].Streaming)
	}
	require.Equal(t, "hello", initial[0].Content)
	require.Equal(t, "hello", initial[0].Blocks[0].Text)
}

func TestProjectionReplaysPreviousCheckpointSchema(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws", "th", "", "u", ThreadView{
		ID: "th", WorkspaceID: "ws", Title: "From journal", Kind: "direct", AgentID: "agent",
	})
	require.NoError(t, err)
	require.NoError(t, j.SaveCheckpoint(1, 8, 1, []byte(`{"lastSeq":1,"threads":{"th":{"id":"th","title":"Stale checkpoint"}}}`)))

	p := NewEngine(j)
	defer p.Close()
	state, err := p.StateFor(1)
	require.NoError(t, err)
	thread, ok := state.GetThread("th")
	require.True(t, ok)
	require.Equal(t, "From journal", thread.Title)
}

func TestCompletedTurnTextIsReadFromJournalAndTimelinePageIsStable(t *testing.T) {
	journalEngine := journal.NewEngine(t.TempDir())
	defer journalEngine.Close()
	projector := NewEngine(journalEngine)
	defer projector.Close()
	_, err := journalEngine.AppendForUser(1, journal.EventThreadCreated, "ws", "th", "", "u", ThreadView{
		ID: "th", WorkspaceID: "ws", Title: "T", Kind: "direct", AgentID: "agent",
	})
	require.NoError(t, err)
	for i := 1; i <= 4; i++ {
		_, err = journalEngine.AppendForUser(1, journal.EventTurnUserMessage, "ws", "th", "u"+string(rune('0'+i)), "u", UserMessage{Content: "message"})
		require.NoError(t, err)
	}
	_, err = journalEngine.AppendForUser(1, journal.EventTurnStarted, "ws", "th", "a1", "agent", map[string]string{"actorName": "Agent"})
	require.NoError(t, err)
	_, err = journalEngine.AppendForUser(1, journal.EventTurnTextDelta, "ws", "th", "a1", "agent", map[string]string{"text": "first"})
	require.NoError(t, err)
	_, err = journalEngine.AppendForUser(1, journal.EventTurnToolEvent, "ws", "th", "a1", "agent", ToolEvent{ToolCallID: "tool-1", Title: "Read", Kind: "read", Status: "completed"})
	require.NoError(t, err)
	_, err = journalEngine.AppendForUser(1, journal.EventTurnTextDelta, "ws", "th", "a1", "agent", map[string]string{"text": "second"})
	require.NoError(t, err)
	_, err = journalEngine.AppendForUser(1, journal.EventTurnThoughtDelta, "ws", "th", "a1", "agent", map[string]string{"text": "thought"})
	require.NoError(t, err)
	_, err = journalEngine.AppendForUser(1, journal.EventTurnCompleted, "ws", "th", "a1", "agent", map[string]string{"status": "done"})
	require.NoError(t, err)

	state, err := projector.StateFor(1)
	require.NoError(t, err)
	state.mu.RLock()
	stored := state.turnByID["a1"]
	require.Empty(t, stored.Content)
	require.Empty(t, stored.Thinking)
	for _, block := range stored.Blocks {
		require.Empty(t, block.Text, "completed transcript bodies must not stay in the tenant projection")
	}
	state.mu.RUnlock()

	all, _ := state.ThreadTimeline("th")
	require.Equal(t, "first\n\nsecond", all[4].Content)
	require.Equal(t, "thought", all[4].Thinking)
	require.Equal(t, []string{"text", "tool_group", "text", "thought"}, []string{all[4].Blocks[0].Kind, all[4].Blocks[1].Kind, all[4].Blocks[2].Kind, all[4].Blocks[3].Kind})

	_, raw, err := state.marshalCheckpoint()
	require.NoError(t, err)
	require.NotContains(t, string(raw), `"text":"first"`)
	require.NotContains(t, string(raw), `"text":"thought"`)
	read := func(before uint64) TimelinePage {
		page, err := state.ReadTimeline(t.Context(), "th", TimelineOptions{Slim: true, Limit: 2, Before: before})
		require.NoError(t, err)
		return page
	}
	page := read(0)
	require.True(t, page.HasMore)
	require.Equal(t, "a1", page.Turns[1].ID)
	require.Equal(t, "first\n\nsecond", page.Turns[1].Content)
	_, err = journalEngine.AppendForUser(1, journal.EventTurnDeleted, "ws", "th", "u4", "u", nil)
	require.NoError(t, err)
	older := read(page.Before)
	require.True(t, older.HasMore)
	require.Equal(t, []string{"u2", "u3"}, []string{older.Turns[0].ID, older.Turns[1].ID})
	oldest := read(older.Before)
	require.False(t, oldest.HasMore)
	require.Equal(t, "u1", oldest.Turns[0].ID)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = state.ReadTimeline(ctx, "th", TimelineOptions{})
	require.ErrorIs(t, err, context.Canceled)
}

func BenchmarkAppendTurnTextFragments(b *testing.B) {
	const deltas = 10000
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		turn := &TurnView{Role: "assistant", Status: "streaming"}
		for range deltas {
			turn.appendDelta("text", 1, "token ")
		}
		if got := turn.joinedText("text"); len(got) != deltas*len("token ") {
			b.Fatalf("unexpected length: %d", len(got))
		}
	}
}

func TestLargeHistoryAcrossCheckpointAndIncrementalSearch(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	_, err := j.AppendForUser(1, journal.EventThreadCreated, "ws", "th", "", "user", ThreadView{ID: "th", WorkspaceID: "ws"})
	require.NoError(t, err)
	const count = 1001
	body := strings.Repeat("测", 1024)
	for start := 0; start < count; start += 100 {
		var batch []journal.BatchEvent
		for n := start; n < min(count, start+100); n++ {
			add := func(kind journal.EventKind, id string, p any) {
				batch = append(batch, journal.BatchEvent{ThreadID: "th", WorkspaceID: "ws", TurnID: id, Kind: kind, Payload: p})
			}
			id := fmt.Sprint(n)
			add(journal.EventTurnUserMessage, "q"+id, UserMessage{Content: "question " + id})
			add(journal.EventTurnStarted, id, nil)
			add(journal.EventTurnTextDelta, id, map[string]string{"text": body})
			add(journal.EventTurnPermissionDecided, id, map[string]any{"auto": true, "requestId": "granted", "optionId": "once"})
			add(journal.EventTurnTextDelta, id, map[string]string{"text": "end " + id})
			add(journal.EventTurnCompleted, id, nil)
		}
		_, err = j.AppendBatchForUser(1, batch)
		require.NoError(t, err)
	}
	p := NewEngine(j)
	st, err := p.StateFor(1)
	require.NoError(t, err)
	seq, raw, err := st.marshalCheckpoint()
	require.NoError(t, err)
	require.NotContains(t, string(raw), body)
	require.NoError(t, j.SaveCheckpoint(1, checkpointSchemaVersion, seq, raw))
	p.Close()
	replay := NewEngine(j)
	defer replay.Close()
	st, err = replay.StateFor(1)
	require.NoError(t, err)
	page, err := st.ReadTimeline(t.Context(), "th", TimelineOptions{Limit: 79, Slim: true})
	require.NoError(t, err)
	require.Len(t, page.Turns, 80)
	require.True(t, page.HasMore)
	require.Equal(t, "q961", page.Turns[0].ID)
	all, err := st.ReadTimeline(t.Context(), "th", TimelineOptions{})
	require.NoError(t, err)
	require.Len(t, all.Turns, 2*count)
	for n := 0; n < count; n++ {
		require.Equal(t, body+"\n\nend "+fmt.Sprint(n), all.Turns[n*2+1].Content)
	}
	_, err = j.AppendForUser(1, journal.EventThreadUpdated, "ws", "th", "", "user", map[string]string{"title": "rename"})
	require.NoError(t, err)
	require.Empty(t, st.SearchSince(seq).turns)
	_, err = j.AppendForUser(1, journal.EventTurnUserMessage, "ws", "th", "last", "user", UserMessage{Content: "next"})
	require.NoError(t, err)
	changes := st.SearchSince(seq)
	require.Len(t, changes.turns, 1)
	require.Nil(t, changes.LiveIDs)
	t.Logf("%d replies, %d body bytes, %d bytes in checkpoint including all metadata and questions", count, count*len(body), len(raw))
}
