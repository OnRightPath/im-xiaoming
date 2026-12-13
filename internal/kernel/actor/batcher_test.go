package actor

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestToolEventBatcher_DropsRepeatedNoOpUpdates(t *testing.T) {
	var mu sync.Mutex
	var emitted []map[string]any
	tb := newToolEventBatcher(func(m map[string]any) {
		mu.Lock()
		emitted = append(emitted, m)
		mu.Unlock()
	})
	defer tb.Close()

	// 1. Initial tool_call
	tb.Push(map[string]any{
		"toolCallId": "0:tool_1",
		"title":      "Edit",
		"kind":       "edit",
		"status":     "pending",
		"rawInput":   nil,
		"rawOutput":  nil,
	})
	// 2. 100 repeated Kimi-style empty in_progress notifications
	for i := 0; i < 100; i++ {
		tb.Push(map[string]any{
			"toolCallId": "0:tool_1",
			"status":     "in_progress",
			"rawInput":   nil,
			"rawOutput":  nil,
		})
	}
	// 3. First real rawInput arrives
	tb.Push(map[string]any{
		"toolCallId": "0:tool_1",
		"kind":       "edit",
		"rawInput":   map[string]any{"path": "index.html"},
	})
	// 4. Terminal completed with rawOutput (and nil rawInput)
	tb.Push(map[string]any{
		"toolCallId": "0:tool_1",
		"status":     "completed",
		"rawInput":   nil,
		"rawOutput":  "Replaced 1 occurrence",
	})
	tb.Close()

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, emitted, 4)
	require.Equal(t, "pending", emitted[0]["status"])
	require.Equal(t, "in_progress", emitted[1]["status"])
	require.Equal(t, map[string]any{"path": "index.html"}, emitted[2]["rawInput"])
	require.Equal(t, "completed", emitted[3]["status"])
	require.Equal(t, "Replaced 1 occurrence", emitted[3]["rawOutput"])
	_, hasNilInput := emitted[3]["rawInput"]
	require.False(t, hasNilInput, "nil rawInput must be omitted so frontend never clobbers prior rawInput")
}

func TestToolEventBatcher_CoalescesRapidStreamingOutputsLosslessly(t *testing.T) {
	var mu sync.Mutex
	var emitted []map[string]any
	now := time.Unix(1700000000, 0)
	tb := newToolEventBatcher(func(m map[string]any) {
		mu.Lock()
		emitted = append(emitted, m)
		mu.Unlock()
	})
	tb.now = func() time.Time { return now }
	defer tb.Close()

	tb.Push(map[string]any{"toolCallId": "t1", "title": "Bash", "status": "in_progress"})
	tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawOutput": "line 1"})
	tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawOutput": "line 1\nline 2"})
	tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawOutput": "line 1\nline 2\nline 3"})

	mu.Lock()
	require.Len(t, emitted, 1, "rapid intermediate rawOutput updates within throttle window should coalesce")
	mu.Unlock()

	tb.Flush()
	mu.Lock()
	require.Len(t, emitted, 2)
	require.Equal(t, "line 1\nline 2\nline 3", emitted[1]["rawOutput"])
	mu.Unlock()
}

func TestDeltaBatcher_PreservesOrderAcrossTextAndThoughtSwitches(t *testing.T) {
	type emittedChunk struct {
		kind string
		text string
	}
	var mu sync.Mutex
	var emitted []emittedChunk
	db := newDeltaBatcher(
		func(chunk string) {
			mu.Lock()
			emitted = append(emitted, emittedChunk{kind: "text", text: chunk})
			mu.Unlock()
		},
		func(chunk string) {
			mu.Lock()
			emitted = append(emitted, emittedChunk{kind: "thought", text: chunk})
			mu.Unlock()
		},
	)

	db.AddThought("plan ")
	db.AddThought("1")
	db.AddText("step 1")
	db.AddThought("plan 2")
	db.AddText("final answer")
	db.Close()

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []emittedChunk{
		{kind: "thought", text: "plan 1"},
		{kind: "text", text: "step 1"},
		{kind: "thought", text: "plan 2"},
		{kind: "text", text: "final answer"},
	}, emitted)
}
