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

func newPlanTestClient(events *[]actor.StreamEvent) *connClient {
	return &connClient{turn: &turnTrack{req: actor.RunRequest{OnEvent: func(event actor.StreamEvent) {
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
	t.Run("Codex update_plan arriving in a later tool update", func(t *testing.T) {
		var events []actor.StreamEvent
		client := newPlanTestClient(&events)
		require.NoError(t, client.SessionUpdate(context.Background(), sdk.SessionNotification{Update: sdk.SessionUpdate{
			ToolCall: &sdk.SessionUpdateToolCall{ToolCallId: "plan-1", Title: "Run update_plan", Kind: sdk.ToolKindOther, Status: sdk.ToolCallStatusInProgress},
		}}))
		require.Len(t, events, 1)
		require.Equal(t, "tool_call", events[0].Type)

		raw := map[string]any{"plan": []any{
			map[string]any{"step": "Inspect", "status": "completed"},
			map[string]any{"step": "Implement", "status": "in_progress"},
		}}
		require.NoError(t, client.SessionUpdate(context.Background(), sdk.SessionNotification{Update: sdk.SessionUpdate{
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
