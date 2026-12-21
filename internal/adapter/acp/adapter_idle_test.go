package acp

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func newMockLiveConn(t *testing.T) *connClient {
	t.Helper()
	pr1, pw1 := io.Pipe()
	pr2, pw2 := io.Pipe()
	c := &connClient{stdin: pw1, born: time.Now()}
	c.alive.Store(true)
	c.rpc = sdk.NewClientSideConnection(c, pw1, pr2)
	t.Cleanup(func() {
		_ = pw1.Close()
		_ = pr1.Close()
		_ = pw2.Close()
		_ = pr2.Close()
	})
	return c
}

func TestAdapter_EvictIdleRespectsInFlightAndTTL(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)

	staleIdle := newMockLiveConn(t)
	staleIdle.lastUsed.Store(time.Now().Add(-10 * time.Minute).UnixNano())

	staleBusy := newMockLiveConn(t)
	staleBusy.inFlight.Store(1)
	staleBusy.lastUsed.Store(time.Now().Add(-10 * time.Minute).UnixNano())

	freshIdle := newMockLiveConn(t)
	freshIdle.lastUsed.Store(time.Now().UnixNano())

	deadFresh := &connClient{}
	deadFresh.alive.Store(false)
	deadFresh.lastUsed.Store(time.Now().UnixNano())

	kStaleIdle := poolKey{userID: 1, threadID: "th-stale-idle", agentID: "a1"}
	kStaleBusy := poolKey{userID: 1, threadID: "th-stale-busy", agentID: "a1"}
	kFreshIdle := poolKey{userID: 1, threadID: "th-fresh-idle", agentID: "a1"}
	kDeadFresh := poolKey{userID: 1, threadID: "th-dead-fresh", agentID: "a1"}

	a.mu.Lock()
	a.conns[kStaleIdle] = staleIdle
	a.conns[kStaleBusy] = staleBusy
	a.conns[kFreshIdle] = freshIdle
	a.conns[kDeadFresh] = deadFresh
	a.mu.Unlock()

	evicted := a.EvictIdle(5 * time.Minute)
	require.Equal(t, 2, evicted)

	a.mu.Lock()
	_, hasStaleIdle := a.conns[kStaleIdle]
	_, hasStaleBusy := a.conns[kStaleBusy]
	_, hasFreshIdle := a.conns[kFreshIdle]
	_, hasDeadFresh := a.conns[kDeadFresh]
	a.mu.Unlock()

	require.False(t, hasStaleIdle, "expired idle connection must be evicted")
	require.False(t, staleIdle.alive.Load(), "evicted connection must be closed")
	require.False(t, hasDeadFresh, "dead idle connection must be evicted immediately")
	require.True(t, hasStaleBusy, "in-flight connection must never be evicted")
	require.True(t, hasFreshIdle, "fresh live idle connection must be retained")
}

func TestAdapter_AcquireConnEvictsMismatchedCWD(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)

	dirA := filepath.Join(t.TempDir(), "ws-a")
	dirB := filepath.Join(t.TempDir(), "ws-b")

	liveA := newMockLiveConn(t)
	liveA.cwd = dirA
	liveA.lastUsed.Store(time.Now().UnixNano())

	key := poolKey{userID: 1, threadID: "th-cwd", agentID: "a1"}
	a.mu.Lock()
	a.conns[key] = liveA
	a.mu.Unlock()

	tc := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dirA}
	ag := &store.AgentRecord{ID: "a1", Command: "/nonexistent-acp-binary"}

	l, err := a.prepareLaunch(t.Context(), actor.RunRequest{Tenant: tc, ThreadID: key.threadID, Agent: ag, CWD: dirA})
	require.NoError(t, err)
	liveA.configHash = l.config

	// Same CWD reuses pooled live connection immediately without respawning.
	got, err := a.acquireConn(context.Background(), actor.RunRequest{
		Tenant: tc, ThreadID: "th-cwd", Agent: ag, CWD: dirA,
	})
	require.NoError(t, err)
	require.Same(t, liveA, got)

	// Never expose the same turn slot to a second prompt.
	_, err = a.acquireConn(context.Background(), actor.RunRequest{Tenant: tc, ThreadID: "th-cwd", Agent: ag, CWD: dirA})
	require.ErrorIs(t, err, errTurnBusy)
	require.EqualValues(t, 0, got.inFlight.Add(-1))

	// Mismatched CWD must evict and close the old connection before attempting respawn.
	_, err = a.acquireConn(context.Background(), actor.RunRequest{
		Tenant: tc, ThreadID: "th-cwd", Agent: ag, CWD: dirB,
	})
	require.Error(t, err, "expected spawn failure for nonexistent binary after eviction")
	require.False(t, liveA.alive.Load(), "mismatched CWD connection must be closed on eviction")

	a.mu.Lock()
	_, stillCached := a.conns[key]
	a.mu.Unlock()
	require.False(t, stillCached, "mismatched CWD connection must be removed from pool")
}
