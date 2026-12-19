package actor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/workspace"
)

func TestFailedTurnRetainsSnapshot(t *testing.T) {
	root := t.TempDir()
	transport := &queueTestTransport{run: func(ctx context.Context, req RunRequest) (*RunResult, error) {
		if err := os.WriteFile(filepath.Join(req.CWD, "changed"), []byte("left on disk"), 0o644); err != nil {
			return nil, err
		}
		return nil, errors.New("agent failed")
	}}
	engine, logbook, projector, user, _ := newQueueTestEnv(t, transport)
	engine.workspace = workspace.NewManager(engine.policy, sandbox.NewEngine("none", false))
	_, err := logbook.Append(user, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "test", "path": root})
	require.NoError(t, err)
	require.NoError(t, engine.SendMessage(user, "th", "edit", false))
	require.Eventually(t, func() bool { return !engine.IsThreadActive(user.UserID, "th") }, 5*time.Second, 10*time.Millisecond)
	state, err := projector.StateFor(user.UserID)
	require.NoError(t, err)
	turns := state.ThreadSnapshot("th").Turns
	require.Len(t, turns, 2)
	require.NotEqual(t, "done", turns[1].Status)
	require.NotNil(t, turns[1].Snapshot)
	require.Equal(t, []string{"changed"}, turns[1].Snapshot.ChangedFiles)
}
