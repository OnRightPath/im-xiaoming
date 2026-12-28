package acp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/store"
)

func newPlanTestClient(events *[]actor.StreamEvent) *connClient {
	return &connClient{acpSessionID: "s", turn: &turnTrack{req: actor.RunRequest{OnEvent: func(event actor.StreamEvent) {
		*events = append(*events, event)
	}}}}
}

func requirePlanEvent(t *testing.T, event actor.StreamEvent, expected []map[string]any) {
	t.Helper()
	require.Equal(t, "plan", event.Type)
	require.Equal(t, expected, event.Data)
}

func TestACPPlanSessionUpdates(t *testing.T) {
	tests := []struct {
		name     string
		update   string
		expected []map[string]any
	}{
		{
			name:     "legacy checklist used by Kimi",
			update:   `{"sessionUpdate":"plan","entries":[{"content":"Inspect","priority":"high","status":"completed"}]}`,
			expected: []map[string]any{{"content": "Inspect", "priority": "high", "status": "completed"}},
		},
		{
			name:   "stable plan update with planId",
			update: `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"implementation","entries":[{"content":"Inspect","priority":"high","status":"completed"},{"content":"Implement","priority":"medium","status":"in_progress"}]}}`,
			expected: []map[string]any{
				{"content": "Inspect", "priority": "high", "status": "completed"},
				{"content": "Implement", "priority": "medium", "status": "in_progress"},
			},
		},
		{
			name:   "markdown checklist",
			update: `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"design","content":"## Steps\n- [x] Inspect\n- [ ] Implement\n1. Verify"}}`,
			expected: []map[string]any{
				{"content": "Inspect", "priority": "", "status": "completed"},
				{"content": "Implement", "priority": "", "status": "pending"},
				{"content": "Verify", "priority": "", "status": "pending"},
			},
		},
		{
			name:   "markdown prose",
			update: `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"design","content":"# Approved plan\n\nPreserve the existing API.\nAdd focused coverage."}}`,
			expected: []map[string]any{
				{"content": "Approved plan", "priority": "", "status": "pending"},
				{"content": "Preserve the existing API. Add focused coverage.", "priority": "", "status": "pending"},
			},
		},
		{
			name:     "empty checklist clears the card",
			update:   `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"implementation","entries":[]}}`,
			expected: []map[string]any{},
		},
		{
			name:     "removal clears the card",
			update:   `{"sessionUpdate":"plan_removed","planId":"implementation"}`,
			expected: []map[string]any{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var events []actor.StreamEvent
			client := newPlanTestClient(&events)
			var notification sdk.SessionNotification
			require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"s","update":`+test.update+`}`), &notification))
			require.NoError(t, client.SessionUpdate(context.Background(), notification))
			require.Len(t, events, 1)
			requirePlanEvent(t, events[0], test.expected)
		})
	}
}

func TestACPPlanToolFallback(t *testing.T) {
	t.Run("Antigravity repeats the same steps on completion", func(t *testing.T) {
		var events []actor.StreamEvent
		client := newPlanTestClient(&events)
		for _, update := range []string{
			`{"sessionUpdate":"tool_call","toolCallId":"s1","title":"Run update_steps","kind":"other","status":"in_progress","rawInput":{"steps":[{"status":"done","title":"Inspect"},{"status":"in_progress","title":"Fix"},{"status":"pending","title":"Test"}]}}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"s1","status":"completed","rawInput":{"steps":[{"status":"done","title":"Inspect"},{"status":"in_progress","title":"Fix"},{"status":"pending","title":"Test"}]}}`,
			`{"sessionUpdate":"tool_call","toolCallId":"s2","title":"update_steps","kind":"other","status":"completed","rawInput":{"steps":[{"status":"done","title":"Inspect"},{"status":"done","title":"Fix"},{"status":"in_progress","title":"Test"}]}}`,
		} {
			var n sdk.SessionNotification
			require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"s","update":`+update+`}`), &n))
			require.NoError(t, client.SessionUpdate(context.Background(), n))
		}
		require.Len(t, events, 5)
		requirePlanEvent(t, events[0], []map[string]any{
			{"content": "Inspect", "priority": "", "status": "completed"},
			{"content": "Fix", "priority": "", "status": "in_progress"},
			{"content": "Test", "priority": "", "status": "pending"},
		})
		require.Equal(t, "tool_call", events[1].Type)
		require.Equal(t, "tool_update", events[2].Type)
		requirePlanEvent(t, events[3], []map[string]any{
			{"content": "Inspect", "priority": "", "status": "completed"},
			{"content": "Fix", "priority": "", "status": "completed"},
			{"content": "Test", "priority": "", "status": "in_progress"},
		})
		require.Equal(t, "tool_call", events[4].Type)
	})

	t.Run("Codex update_plan arriving in a later tool update", func(t *testing.T) {
		var events []actor.StreamEvent
		client := newPlanTestClient(&events)
		require.NoError(t, client.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s", Update: sdk.SessionUpdate{
			ToolCall: &sdk.SessionUpdateToolCall{ToolCallId: "plan-1", Title: "Run update_plan", Kind: sdk.ToolKindOther, Status: sdk.ToolCallStatusInProgress},
		}}))
		require.Len(t, events, 1)
		require.Equal(t, "tool_call", events[0].Type)

		raw := map[string]any{"plan": []any{
			map[string]any{"step": "Inspect", "status": "completed"},
			map[string]any{"step": "Implement", "status": "in_progress"},
		}}
		require.NoError(t, client.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s", Update: sdk.SessionUpdate{
			ToolCallUpdate: &sdk.SessionToolCallUpdate{ToolCallId: "plan-1", RawInput: raw},
		}}))
		require.Len(t, events, 3)
		requirePlanEvent(t, events[1], []map[string]any{
			{"content": "Inspect", "priority": "", "status": "completed"},
			{"content": "Implement", "priority": "", "status": "in_progress"},
		})
		require.Equal(t, "tool_update", events[2].Type)
	})

	t.Run("Claude and OpenCode TodoWrite", func(t *testing.T) {
		entries, ok := planEntriesFromTool("TodoWrite", `{"todos":[{"content":"Inspect","status":"completed","priority":"high"},{"activeForm":"Implementing","status":"in_progress"}]}`)
		require.True(t, ok)
		require.Equal(t, []sdk.PlanEntry{
			{Content: "Inspect", Priority: sdk.PlanEntryPriorityHigh, Status: sdk.PlanEntryStatusCompleted},
			{Content: "Implementing", Status: sdk.PlanEntryStatusInProgress},
		}, entries)
	})

	t.Run("ExitPlanMode markdown", func(t *testing.T) {
		entries, ok := planEntriesFromTool("ExitPlanMode", map[string]any{"plan": "1. Inspect\n2. Implement"})
		require.True(t, ok)
		require.Equal(t, []sdk.PlanEntry{
			{Content: "Inspect", Status: sdk.PlanEntryStatusPending},
			{Content: "Implement", Status: sdk.PlanEntryStatusPending},
		}, entries)
	})

	t.Run("unrelated tools are ignored", func(t *testing.T) {
		_, ok := planEntriesFromTool("Read", map[string]any{"todos": []any{map[string]any{"content": "not a plan"}}})
		require.False(t, ok)
	})
}

func TestACPPlanCapabilityEndToEnd(t *testing.T) {
	adapter := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), time.Minute)
	defer adapter.CloseAll()
	tc := testAdminTenant(t)
	var events []actor.StreamEvent
	result, err := adapter.RunTurn(context.Background(), actor.RunRequest{
		Tenant: tc, ThreadID: "plan-thread", Agent: helperAgentRecord("plan-agent", "plan-updates"),
		CWD: tc.WorkspaceRoot, Prompt: "implement the plan",
		OnEvent: func(event actor.StreamEvent) {
			if event.Type == "plan" {
				events = append(events, event)
			}
		},
	})
	require.NoError(t, err)
	require.Equal(t, "end_turn", result.StopReason)
	require.Len(t, events, 1)
	requirePlanEvent(t, events[0], []map[string]any{
		{"content": "Inspect the workspace", "priority": "", "status": "pending"},
		{"content": "Implement the approved plan", "priority": "", "status": "pending"},
	})
}

func TestCodexPlanFreshAndResumed(t *testing.T) {
	adapter := NewAdapter(policy.NewGate(nil), sandbox.NewEngine(sandbox.ModeDisabled, true), time.Minute)
	defer adapter.CloseAll()
	tc := testAdminTenant(t)
	ag := helperAgentRecord("secondary-account", "codex-progress")
	ag.Env["CODEX_HOME"] = t.TempDir()
	ag.Backend = "codex"
	req := actor.RunRequest{
		Tenant: tc, ThreadID: "th", Agent: ag, CWD: tc.WorkspaceRoot, Profile: actor.ProfileChat,
		Prompt: "继续", FreshSessionPrompt: "检查并验证",
	}
	for range 2 {
		var events []actor.StreamEvent
		req.OnEvent = func(e actor.StreamEvent) { events = append(events, e) }
		res, err := adapter.RunTurn(context.Background(), req)
		require.NoError(t, err)
		require.NotEmpty(t, res.ACPSessionID)
		if req.ACPSessionID != "" {
			require.Equal(t, req.ACPSessionID, res.ACPSessionID)
		}
		req.ACPSessionID = res.ACPSessionID
		require.Len(t, events, 2)
		requirePlanEvent(t, events[0], []map[string]any{
			{"content": "检查", "status": "completed", "priority": ""},
			{"content": "验证", "status": "in_progress", "priority": ""},
		})
		require.Equal(t, actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": "1. 普通列表\n2. 第二项"}}, events[1])
	}
}

func TestCodexPlanBoundaries(t *testing.T) {
	codex := &store.AgentRecord{Backend: "codex"}
	for _, req := range []actor.RunRequest{
		{Agent: codex, Profile: actor.ProfileReview},
		{Agent: codex, Profile: actor.ProfileChat, Prompt: "/review main.go"},
		{Agent: codex, Profile: actor.ProfileChat, Prompt: "[User]\n# 白板教学续讲"},
		{Agent: &store.AgentRecord{Backend: "kimi"}, Profile: actor.ProfileChat},
		{Agent: &store.AgentRecord{Backend: "antigravity"}, Profile: actor.ProfileChat},
	} {
		require.False(t, useCodexPlan(req))
	}
	const marked = `<im-xiaoming-plan>[{"content":"检查","status":"in_progress"}]</im-xiaoming-plan>`
	var events []actor.StreamEvent
	c := &connClient{acpSessionID: "s"}
	req := actor.RunRequest{Agent: codex, Profile: actor.ProfileChat, OnEvent: func(e actor.StreamEvent) { events = append(events, e) }}
	c.beginTurn(req)
	send := func(u sdk.SessionUpdate) {
		require.NoError(t, c.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s", Update: u}))
	}
	chunk := func(phase, text string) {
		u := sdk.UpdateAgentMessageText(text)
		u.AgentMessageChunk.Meta = map[string]any{"codex": map[string]any{"phase": phase}}
		send(u)
	}
	for _, example := range []struct{ phase, text string }{
		{"final_answer", marked},
		{"", marked},
		{"commentary", "- [x] 读文件\n- [ ] 写测试"},
		{"commentary", "<im-xiaoming-plan>未写完"},
		{"commentary", planStart + strings.Repeat("x", 16*1024)},
		{"commentary", `<im-xiaoming-plan>[{"content":"A","status":"bad"}]</im-xiaoming-plan>`},
	} {
		events = nil
		chunk(example.phase, example.text)
		c.flushStream()
		require.Equal(t, []actor.StreamEvent{{Type: "text_delta", Data: map[string]string{"text": example.text}}}, events)
	}
	events = nil
	chunk("commentary", "示例\n~~~\n")
	chunk("commentary", marked)
	c.flushStream()
	require.Len(t, events, 2)
	require.Equal(t, "text_delta", events[1].Type)

	events = nil
	chunk("commentary", marked)
	send(sdk.SessionUpdate{Plan: &sdk.SessionUpdatePlan{Entries: []sdk.PlanEntry{{Content: "检查", Status: sdk.PlanEntryStatusCompleted}}}})
	chunk("commentary", marked)
	require.Len(t, events, 2, "a fallback must not overwrite the native plan")
	requirePlanEvent(t, events[1], []map[string]any{{"content": "检查", "status": "completed", "priority": ""}})
	c.endTurn()
	c.beginTurn(req)
	chunk("commentary", marked)
	require.Len(t, events, 3, "native plan precedence must reset each turn")
}

func TestCodexPlanMessageIDs(t *testing.T) {
	var stream codexPlanStream
	chunk := func(id sdk.MessageId, text string) (string, []sdk.PlanEntry) {
		u := sdk.UpdateAgentMessageText(text)
		u.AgentMessageChunk.Meta = map[string]any{"codex": map[string]any{"phase": "commentary"}}
		u.AgentMessageChunk.MessageId = &id
		return stream.consume(u.AgentMessageChunk)
	}
	const marked = `<im-xiaoming-plan>[{"content":"复查","status":"completed"}]</im-xiaoming-plan>`
	text, entries := chunk("1", marked+"示例")
	require.Len(t, entries, 1)
	require.Equal(t, "示例", text)
	text, entries = chunk("1", marked)
	require.Nil(t, entries)
	require.Equal(t, marked, text)
	text, entries = chunk("2", marked[:10])
	require.Empty(t, text)
	require.Nil(t, entries)
	text, entries = chunk("3", marked)
	require.Equal(t, marked[:10], text)
	require.Len(t, entries, 1)
}

func TestACPPlanToolIDIsLocalToTurn(t *testing.T) {
	var events []actor.StreamEvent
	c := newPlanTestClient(&events)
	req := c.turn.req
	c.emitToolPlan(c.turn, "reused", "Run update_steps", nil)
	c.endTurn()
	c.beginTurn(req)
	c.emitToolPlan(c.turn, "reused", "", map[string]any{"steps": []any{"unrelated"}})
	require.Empty(t, events)
}
