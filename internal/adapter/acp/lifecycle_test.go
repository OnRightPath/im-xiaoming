package acp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
)

func TestTurnLifecycle(t *testing.T) {
	const active = `{"goal":{"status":"active"}}`
	const idle = `{"codex":{"threadStatus":{"type":"idle"}}}`
	const busy = `{"codex":{"threadStatus":{"type":"active"}}}`
	const childA = `{"dsh":{"event":"subagent/lifecycle","subagent":{"state":"started","runId":"a"}}}`
	const childB = `{"dsh":{"event":"subagent/lifecycle","subagent":{"state":"started","runId":"b"}}}`
	const finishA = `{"dsh":{"event":"subagent/lifecycle","subagent":{"state":"finished","runId":"a"}}}`
	const finishB = `{"dsh":{"event":"subagent/lifecycle","subagent":{"state":"finished","runId":"b"}}}`
	for _, tc := range []struct {
		name            string
		before          []string
		after, wantStop string
	}{
		{"standard", nil, "", "end_turn"},
		{"unknown", []string{`{"running":true,"goal":true,"piAcp":{"running":"true"}}`}, "", "end_turn"},
		{"already settled", []string{active, `{"goal":{"status":"complete"}}`}, "", "end_turn"},
		{"idle between goal turns", []string{active, busy, idle, active, `{"goal":{}}`}, `{"goal":{"status":"complete"}}`, "end_turn"},
		{"thread still streaming", []string{busy, active, `{"goal":{"status":"complete"}}`}, idle, "end_turn"},
		{"cleared", []string{active}, `{"goal":null}`, "end_turn"},
		{"paused", []string{active}, `{"goal":{"status":"paused"}}`, "paused"},
		{"blocked", []string{active}, `{"goal":{"status":"blocked"}}`, "blocked"},
		{"limited", []string{active}, `{"goal":{"status":"limited"}}`, "limited"},
		{"thread failed", []string{busy, active}, `{"codex":{"threadStatus":{"type":"systemError"}}}`, "blocked"},
		{"pi", []string{`{"piAcp":{"running":true}}`}, `{"piAcp":{"running":false}}`, "end_turn"},
		{"parallel children", []string{childA, childA, childB, finishA, finishA}, finishB, "end_turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			c := &connClient{acpSessionID: "current"}
			turn := c.beginTurn(actor.RunRequest{})
			send := func(id, meta string) {
				var n sdk.SessionNotification
				require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"`+id+`","update":{"sessionUpdate":"session_info_update","_meta":`+meta+`}}`), &n))
				require.NoError(t, c.SessionUpdate(ctx, n))
			}
			for _, meta := range tc.before {
				send("current", meta)
			}
			send("other", `{"goal":null}`)
			// The event is the synchronization point: no sleeps or scheduling assumptions.
			background := false
			stop, err := turn.lifecycle.finish(ctx, sdk.StopReasonEndTurn, nil, func(ev actor.StreamEvent) {
				require.Equal(t, "background", ev.Type)
				require.False(t, background)
				require.NotEmpty(t, tc.after)
				background = true
				send("current", tc.after)
			})
			require.NoError(t, err)
			require.Equal(t, tc.after != "", background)
			require.Equal(t, tc.wantStop, stop)
		})
	}
}

func TestActiveGoalCarriesAcrossPromptTurnsAndSessionReload(t *testing.T) {
	c := &connClient{acpSessionID: "current", meta: &actor.AgentMeta{}}
	send := func(meta string) {
		var n sdk.SessionNotification
		require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"current","update":{"sessionUpdate":"session_info_update","_meta":`+meta+`}}`), &n))
		require.NoError(t, c.SessionUpdate(context.Background(), n))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// Session restoration may publish the active goal before the first prompt.
	send(`{"goal":{"status":"active"}}`)
	firstTurn := c.beginTurn(actor.RunRequest{})
	require.Contains(t, firstTurn.lifecycle.work.active, "goal")
	c.endTurn()

	// A continuation prompt may not repeat an unchanged goal snapshot.
	turn := c.beginTurn(actor.RunRequest{})
	background := false
	stop, err := turn.lifecycle.finish(ctx, sdk.StopReasonEndTurn, nil, func(ev actor.StreamEvent) {
		require.Equal(t, "background", ev.Type)
		background = true
		send(`{"goal":{"status":"complete"}}`)
	})
	require.NoError(t, err)
	require.True(t, background)
	require.Equal(t, "end_turn", stop)
	c.endTurn()

	send(`{"goal":{"status":"active"}}`)
	c.installSession("replacement", nil, nil, false)
	turn = c.beginTurn(actor.RunRequest{})
	stop, err = turn.lifecycle.finish(ctx, sdk.StopReasonEndTurn, nil, nil)
	require.NoError(t, err)
	require.Equal(t, "end_turn", stop)
}

func TestBackgroundAbort(t *testing.T) {
	for _, stop := range []sdk.StopReason{sdk.StopReasonCancelled, sdk.StopReasonMaxTokens, sdk.StopReasonRefusal, sdk.StopReasonMaxTurnRequests} {
		var l turnLifecycle
		l.observe(map[string]any{"piAcp": map[string]any{"running": true}})
		got, err := l.finish(context.Background(), stop, nil, func(actor.StreamEvent) { t.Fatal("terminal stop entered background") })
		require.NoError(t, err)
		require.Equal(t, string(stop), got)
	}
	for _, disconnect := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		closed := make(chan struct{})
		var l turnLifecycle
		l.observe(map[string]any{"piAcp": map[string]any{"running": true}})
		_, err := l.finish(ctx, sdk.StopReasonEndTurn, closed, func(actor.StreamEvent) {
			if disconnect {
				close(closed)
			} else {
				cancel()
			}
		})
		cancel()
		if disconnect {
			require.ErrorContains(t, err, "disconnected")
		} else {
			require.ErrorIs(t, err, context.Canceled)
		}
	}
}

func TestACPBackgroundStream(t *testing.T) {
	a := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), 5*time.Minute)
	defer a.CloseAll()
	tc := testAdminTenant(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	text := make(chan string, 1)
	req := actor.RunRequest{
		Tenant: tc, Agent: helperAgentRecord("mock-background", "background"), ThreadID: "th", CWD: tc.WorkspaceRoot, Prompt: "start",
		OnEvent: func(ev actor.StreamEvent) {
			if ev.Type == "text_delta" {
				text <- ev.Data.(map[string]string)["text"]
			}
		},
	}
	res, err := a.RunTurn(ctx, req)
	require.NoError(t, err)
	require.Equal(t, "paused", res.StopReason)
	select {
	case got := <-text:
		require.Equal(t, "after prompt", got)
	default:
		t.Fatal("lost background text")
	}
	req.ACPSessionID = res.ACPSessionID
	req.Prompt = "next"
	res, err = a.RunTurn(ctx, req)
	require.NoError(t, err)
	require.Equal(t, "end_turn", res.StopReason)
}
