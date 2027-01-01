package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/store"
)

type controlledTransport struct {
	fakeActorTransport
	begun   chan bool
	proceed chan struct{}
}

func (transport *controlledTransport) RunTurn(ctx context.Context, request actor.RunRequest) (*actor.RunResult, error) {
	transport.begun <- request.AutoApprove
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-transport.proceed:
		return &actor.RunResult{StopReason: "end_turn"}, nil
	}
}

func TestScheduledRunEndsBeforeManualFollowup(t *testing.T) {
	transport := &controlledTransport{begun: make(chan bool, 3), proceed: make(chan struct{}, 2)}
	service, _, projector, user, workspaceID := setupTestScheduler(t, transport)
	thread := projection.ThreadView{ID: "shared", Title: "Shared task", Kind: "direct", WorkspaceID: workspaceID, AgentID: "test-agent"}
	_, err := service.journal.Append(user, journal.EventThreadCreated, workspaceID, thread.ID, "", "test", thread)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan execOutcome, 1)
	go func() { done <- service.dispatchAndAwaitAgentTurn(ctx, user, thread.ID, "scheduled", false) }()
	awaitStart := func() bool {
		select {
		case approve := <-transport.begun:
			return approve
		case <-time.After(3 * time.Second):
			t.Fatal("message did not start")
			return false
		}
	}
	require.False(t, awaitStart())
	require.NoError(t, service.actor.SendMessage(user, thread.ID, "manual", false))
	transport.proceed <- struct{}{}
	require.True(t, awaitStart())
	select {
	case outcome := <-done:
		require.Equal(t, store.RunStatusSucceeded, outcome.status)
	case <-time.After(time.Second):
		t.Fatal("scheduler waited for an unrelated message")
	}
	cancel()
	_, err = service.actor.StartMessage(user, thread.ID, "busy", true)
	require.ErrorContains(t, err, "busy")
	transport.proceed <- struct{}{}
	require.Eventually(t, func() bool { return !service.actor.IsThreadActive(user.UserID, thread.ID) }, 3*time.Second, 10*time.Millisecond)
	state, err := projector.StateFor(user.UserID)
	require.NoError(t, err)
	turns := state.ThreadSnapshot(thread.ID).Turns
	require.Len(t, turns, 4)
	require.Equal(t, "done", turns[3].Status)
}

func TestFinishedRunCannotCancelNextMessage(t *testing.T) {
	transport := &controlledTransport{begun: make(chan bool, 2), proceed: make(chan struct{}, 2)}
	service, _, projector, user, workspaceID := setupTestScheduler(t, transport)
	thread := projection.ThreadView{ID: "shared", Title: "Shared task", Kind: "direct", WorkspaceID: workspaceID, AgentID: "test-agent"}
	_, err := service.journal.Append(user, journal.EventThreadCreated, workspaceID, thread.ID, "", "test", thread)
	require.NoError(t, err)
	run, err := service.actor.StartMessage(user, thread.ID, "scheduled", false)
	require.NoError(t, err)
	require.NoError(t, service.actor.SendMessage(user, thread.ID, "manual", false))
	transport.proceed <- struct{}{}
	require.Eventually(t, func() bool { return len(transport.begun) == 2 }, 3*time.Second, 10*time.Millisecond)
	select {
	case <-run.Done:
	default:
		t.Fatal("scheduled message still active")
	}
	run.Cancel()
	transport.proceed <- struct{}{}
	require.Eventually(t, func() bool { return !service.actor.IsThreadActive(user.UserID, thread.ID) }, 3*time.Second, 10*time.Millisecond)
	state, err := projector.StateFor(user.UserID)
	require.NoError(t, err)
	turns := state.ThreadSnapshot(thread.ID).Turns
	require.Len(t, turns, 4)
	require.Equal(t, "done", turns[3].Status)
}
