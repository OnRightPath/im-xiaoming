package actor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/store"
)

func TestPracticeTextAvoidsDrawingGuideAndPinsRecipient(t *testing.T) {
	transport := &queueTestTransport{}
	runtime, j, proj, user, dir := newQueueTestEnv(t, transport)
	req := MessageRequest{ThreadID: "th", ClientID: "practice-message", Content: "为什么设备不在第一位？", PracticeWorkspace: "ws", PracticeAgent: "another"}
	_, err := runtime.SubmitMessage(user, req)
	require.Error(t, err)
	req.PracticeAgent = "a1"
	req.PracticeWorkspace = "other"
	_, err = runtime.SubmitMessage(user, req)
	require.Error(t, err)
	req.PracticeWorkspace = "ws"
	first, err := runtime.SubmitMessage(user, req)
	require.NoError(t, err)
	duplicate, err := runtime.SubmitMessage(user, req)
	require.NoError(t, err)
	require.True(t, duplicate.Duplicate)
	require.Eventually(t, func() bool { return len(transport.snapshotExecuted()) == 1 }, time.Second, time.Millisecond)
	prompt := transport.snapshotExecuted()[0]
	require.Contains(t, prompt, req.Content)
	require.NotContains(t, prompt, inlineWhiteboardGuide)
	require.Contains(t, prompt, "请用文字回应")
	require.Contains(t, buildFreshSessionPrompt("", "", req.Content), inlineWhiteboardGuide)
	require.Eventually(t, func() bool { return !runtime.IsThreadActive(user.UserID, "th") }, time.Second, time.Millisecond)
	_, err = j.Append(user, journal.EventTurnUserMessage, "ws", "th", "resume", "user", projection.UserMessage{Content: req.Content, PracticeAgent: "a1", PracticeWorkspace: "ws"})
	require.NoError(t, err)
	state, err := proj.StateFor(user.UserID)
	require.NoError(t, err)
	thread, _ := state.GetThread("th")
	thread.ACPSessions = map[string]string{"a1": "existing"}
	prepared, err := runtime.preparePrompts(t.Context(), user, thread, &store.AgentRecord{ID: "a1"}, dir, "resume", "next", req.Content, nil, nil)
	require.NoError(t, err)
	require.NotContains(t, prepared.current, inlineWhiteboardGuide)
	require.Contains(t, prepared.current, req.Content)
	recovered, guide, err := prepared.buildFresh(t.Context())
	require.NoError(t, err)
	require.False(t, guide)
	require.NotContains(t, recovered, inlineWhiteboardGuide)
	require.Contains(t, recovered, req.Content)
	req.PracticeAgent, req.PracticeWorkspace = "", ""
	req.ClientID = first.TurnID
	_, err = runtime.SubmitMessage(user, req)
	require.ErrorIs(t, err, errClientIDConflict)
}

func TestRetellZeroIsNotMissing(t *testing.T) {
	parsed := parseRetellFeedback(`{"score":0,"feedback":"需要重看前提"}`)
	require.NotNil(t, parsed.Score)
	require.Zero(t, *parsed.Score)
	for _, raw := range []string{`{}`, `{"score":-3}`, `{"score":101}`, `{"score":null}`, "invalid"} {
		require.Nil(t, parseRetellFeedback(raw).Score)
	}
}
