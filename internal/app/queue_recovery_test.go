package app_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
)

func TestBuildResumesOnlyUnstartedQueue(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.BootstrapPass = "queue-restart-test"
	cfg.StudioAgentBin = buildStudioAgent(t)
	first, err := app.Build(cfg)
	require.NoError(t, err)
	user, err := first.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	for _, id := range []string{"queued-first", "queued-second"} {
		_, err = first.Journal.AppendForUser(user.ID, journal.EventTurnQueued, "ws-default", "thread-welcome", "", user.Username, projection.QueueItem{ID: id, Content: id, IsolatedTargets: []string{}})
		require.NoError(t, err)
	}
	first.Close()
	for range 2 {
		restarted, err := app.Build(cfg)
		require.NoError(t, err)
		state, err := restarted.Proj.StateFor(user.ID)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			thread, ok := state.GetThread("thread-welcome")
			return ok && len(thread.Queue) == 0 && !restarted.Actor.IsThreadActive(user.ID, thread.ID)
		}, 10*time.Second, 20*time.Millisecond)
		turns := state.ThreadSnapshot("thread-welcome").Turns
		require.Len(t, turns, 4)
		require.Equal(t, "queued-first", turns[0].ID)
		require.Equal(t, "done", turns[1].Status)
		require.Equal(t, "queued-second", turns[2].ID)
		require.Equal(t, "done", turns[3].Status)
		restarted.Close()
	}
}
