package actor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
)

func TestBackgroundTurnReplay(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	live := projection.NewEngine(j)
	defer live.Close()
	_, err := live.StateFor(1)
	require.NoError(t, err)
	log := turnJournal{engine: j, userID: 1, workspaceID: "ws", threadID: "th", turnID: "reply", actorID: "a"}
	require.NoError(t, log.append(journal.EventThreadCreated, projection.ThreadView{ID: "th", WorkspaceID: "ws", AgentID: "a"}))
	require.NoError(t, log.append(journal.EventTurnStarted, struct{}{}))
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := newTurnStream(log, nil, cancel)
	stream.onEvent(StreamEvent{Type: "background"})
	stream.onEvent(StreamEvent{Type: "text_delta", Data: map[string]string{"text": "late"}})
	require.NoError(t, stream.close())

	check := func(p *projection.Engine, running bool) *projection.TurnView {
		state, err := p.StateFor(1)
		require.NoError(t, err)
		thread, ok := state.GetThread("th")
		require.True(t, ok)
		require.Equal(t, running, thread.Running)
		turns, _ := state.ThreadTimelineSlim("th")
		require.Len(t, turns, 1)
		require.Equal(t, running, turns[0].Background)
		require.Equal(t, "late", turns[0].Content)
		return turns[0]
	}
	require.Equal(t, "streaming", check(live, true).Status)
	require.NoError(t, log.complete("paused", projection.UsageEntry{}, 0, 0, nil))
	require.NoError(t, log.append(journal.EventTurnBackground, struct{}{}))
	live.Close()
	replayed := projection.NewEngine(j)
	defer replayed.Close()
	require.Equal(t, "paused", check(replayed, false).Status)
}
