package actor

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/store"
)

func sessionFixture(test testing.TB, rounds int) func(context.Context, bool) (turnPrompts, error) {
	test.Helper()
	engine, log, proj, user, dir := newQueueTestEnv(test, &queueTestTransport{})
	var events []journal.BatchEvent
	add := func(kind journal.EventKind, turnID string, payload any) {
		events = append(events, journal.BatchEvent{Kind: kind, WorkspaceID: "ws", ThreadID: "th", TurnID: turnID, ActorID: "a1", Payload: payload})
	}
	answer := journal.TextDelta{Text: "示例内容" + strings.Repeat("a", 8180)}
	for index := range rounds {
		id := fmt.Sprint(index)
		add(journal.EventTurnUserMessage, "u"+id, projection.UserMessage{Content: "question " + id})
		add(journal.EventTurnStarted, "a"+id, struct{}{})
		add(journal.EventTurnTextDelta, "a"+id, answer)
		add(journal.EventTurnCompleted, "a"+id, map[string]string{"status": "done"})
	}
	add(journal.EventTurnUserMessage, "u-latest", projection.UserMessage{Content: "continue"})
	add(journal.EventTurnStarted, "a-latest", struct{}{})
	_, err := log.AppendBatchForUser(user.UserID, events)
	require.NoError(test, err)
	state, err := proj.StateFor(user.UserID)
	require.NoError(test, err)
	thread, found := state.GetThread("th")
	require.True(test, found)
	agent := &store.AgentRecord{ID: "a1", Name: "Agent 1", Enabled: true}
	return func(ctx context.Context, resume bool) (turnPrompts, error) {
		current := *thread
		if resume {
			current.ACPSessions = map[string]string{"a1": "fixture"}
		}
		return engine.preparePrompts(ctx, user, &current, agent, dir, "u-latest", "a-latest", "continue", nil, nil)
	}
}

func TestPromptHistoryDeferredUntilSessionFallback(t *testing.T) {
	prepare := sessionFixture(t, 40)
	warm, err := prepare(t.Context(), true)
	require.NoError(t, err)
	require.Empty(t, warm.fresh)
	require.NotNil(t, warm.buildFresh)
	require.NotContains(t, warm.current, "question 0")
	request := RunRequest{Prompt: warm.current, buildFresh: warm.buildFresh}
	resumed := request
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = resumed.SelectSessionPrompt(cancelled, false)
	require.NoError(t, err)
	require.Nil(t, resumed.buildFresh)
	require.Equal(t, warm.current, resumed.Prompt)
	failed := request
	_, err = failed.SelectSessionPrompt(cancelled, true)
	require.ErrorIs(t, err, context.Canceled)
	cold, err := prepare(t.Context(), false)
	require.NoError(t, err)
	guide, err := request.SelectSessionPrompt(t.Context(), true)
	require.NoError(t, err)
	require.Equal(t, cold.sentGuide, guide)
	require.Contains(t, cold.current, "question 0")
	require.Contains(t, cold.current, "示例内容")
	require.Equal(t, cold.current, request.Prompt)
}

func BenchmarkSessionPrompt(bench *testing.B) {
	prepare := sessionFixture(bench, 1000)
	for _, fresh := range []bool{false, true} {
		name := "resume"
		if fresh {
			name = "rebuild"
		}
		bench.Run(name, func(bench *testing.B) {
			ctx := bench.Context()
			bench.ReportAllocs()
			for bench.Loop() {
				prompts, err := prepare(ctx, true)
				if err != nil {
					bench.Fatal(err)
				}
				request := RunRequest{Prompt: prompts.current, buildFresh: prompts.buildFresh}
				if _, err := request.SelectSessionPrompt(ctx, fresh); err != nil {
					bench.Fatal(err)
				}
			}
		})
	}
}
