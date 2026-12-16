package journal_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
)

func TestLegacyContextReplay(t *testing.T) {
	dir := t.TempDir()
	engine := journal.NewEngine(dir)
	data := map[string]any{"inputTokens": 0, "outputTokens": 506393, "costUsd": 7.595895, "durationMs": 71529}
	var ids []string
	for _, kind := range []journal.EventKind{journal.EventTurnCompleted, journal.EventUsageRecorded, journal.EventUsageRecorded} {
		ev, err := engine.AppendForUser(2, kind, "ws", "th", "turn", "actor", data)
		require.NoError(t, err)
		ids = append(ids, ev.ID)
	}
	cp := []byte(`{"lastSeq":3}`)
	require.NoError(t, engine.SaveCheckpoint(2, 5, 3, cp))
	engine.Close()
	raw, err := json.Marshal(ids[:2])
	require.NoError(t, err)
	p := filepath.Join(dir, "legacy-context-events.json")
	require.NoError(t, os.WriteFile(p, raw, 0600))
	engine = journal.NewEngine(dir)
	_, _, found, err := engine.LoadCheckpoint(2, 5)
	require.NoError(t, err)
	require.False(t, found)
	events, err := engine.Replay(2, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 3)
	require.JSONEq(t, `{"contextUsed":506393,"durationMs":71529,"usageUnavailable":true}`, string(events[0].Payload))
	require.JSONEq(t, `{"durationMs":71529,"usageUnavailable":true}`, string(events[1].Payload))
	require.Contains(t, string(events[2].Payload), "506393")
	require.NoError(t, engine.SaveCheckpoint(2, 5, 3, cp))
	engine.Close()
	engine = journal.NewEngine(dir)
	_, _, found, err = engine.LoadCheckpoint(2, 5)
	require.NoError(t, err)
	require.True(t, found)
	engine.Close()
	require.NoError(t, os.Remove(p))
	engine = journal.NewEngine(dir)
	defer engine.Close()
	_, _, found, err = engine.LoadCheckpoint(2, 5)
	require.NoError(t, err)
	require.False(t, found)
	events, err = engine.Replay(2, 0, 3)
	require.NoError(t, err)
	require.JSONEq(t, string(events[2].Payload), string(events[0].Payload))
}
