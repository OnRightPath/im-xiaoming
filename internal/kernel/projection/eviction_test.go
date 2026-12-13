package projection

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
)

func TestEngine_ConcurrentColdLoadsTrimBackToMaxCachedTenants(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()

	eng := NewEngine(j)
	defer eng.Close()

	const totalTenants = 100
	var arrived sync.WaitGroup
	arrived.Add(totalTenants)
	release := make(chan struct{})

	eng.beforeReplayHook = func(_ int64) {
		arrived.Done()
		<-release
	}

	var done sync.WaitGroup
	done.Add(totalTenants)
	for uid := int64(1); uid <= totalTenants; uid++ {
		go func(id int64) {
			defer done.Done()
			st, err := eng.StateFor(id)
			require.NoError(t, err)
			require.NotNil(t, st)
		}(uid)
	}

	arrived.Wait()

	eng.mu.RLock()
	peak := len(eng.entries)
	eng.mu.RUnlock()
	require.Equal(t, totalTenants, peak, "all concurrent cold loads should overlap in cache")

	close(release)
	done.Wait()

	eng.mu.RLock()
	finalCount := len(eng.entries)
	eng.mu.RUnlock()
	require.LessOrEqual(t, finalCount, maxCachedTenants, "cache must trim back to configured tenant limit after loads finish")
	require.Equal(t, maxCachedTenants, finalCount)
}

func TestEngine_RunningTenantsTrimWhenBecomingIdle(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()

	eng := NewEngine(j)
	eng.maxTenants = 4
	defer eng.Close()

	// Create 8 tenants that all have active streaming threads (protected from eviction).
	for uid := int64(1); uid <= 8; uid++ {
		_, err := eng.StateFor(uid)
		require.NoError(t, err)
		_, err = j.AppendForUser(uid, journal.EventThreadCreated, "ws-1", "th-1", "", "u", ThreadView{
			ID: "th-1", WorkspaceID: "ws-1", Title: "Run", Kind: "direct", AgentID: "a1",
		})
		require.NoError(t, err)
		_, err = j.AppendForUser(uid, journal.EventTurnStarted, "ws-1", "th-1", "turn-1", "a1", map[string]string{"actorName": "A1"})
		require.NoError(t, err)
	}

	eng.mu.RLock()
	require.Equal(t, 8, len(eng.entries), "running tenants must stay protected from eviction")
	eng.mu.RUnlock()

	// Finish all 8 turns; becoming idle must trim cache back down to maxTenants (4).
	for uid := int64(1); uid <= 8; uid++ {
		_, err := j.AppendForUser(uid, journal.EventTurnCompleted, "ws-1", "th-1", "turn-1", "a1", map[string]any{"status": "done"})
		require.NoError(t, err)
	}

	eng.mu.RLock()
	finalCount := len(eng.entries)
	eng.mu.RUnlock()
	require.Equal(t, 4, finalCount, "cache must trim once protected tenants become idle")
}

func TestPendingSendStaysLiveUntilFailedStart(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := NewEngine(j)
	p.maxTenants = 1
	defer p.Close()
	st, err := p.StateFor(1)
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventThreadCreated, "ws", "th", "", "u", ThreadView{ID: "th"})
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnUserMessage, "ws", "th", "u1", "u", map[string]bool{"awaitingStart": true})
	require.NoError(t, err)
	_, err = p.StateFor(2)
	require.NoError(t, err)
	_, err = j.AppendForUser(1, journal.EventTurnInterrupted, "ws", "th", "a1", "a", map[string]bool{"startFailed": true})
	require.NoError(t, err)
	turns, _ := st.ThreadTimeline("th")
	require.Len(t, turns, 2)
	require.False(t, st.hasRunningThreads())
	p.mu.RLock()
	n := len(p.entries)
	p.mu.RUnlock()
	require.Equal(t, 1, n)
}
