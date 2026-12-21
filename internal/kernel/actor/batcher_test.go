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

func TestToolEventBatcher_ConcurrentPushAndFlushPreservesOrdering(t *testing.T) {
	t.Run("first_seen_emits_before_buffered_flush", func(t *testing.T) {
		var mu sync.Mutex
		var emitted []map[string]any
		inFirstEmit := make(chan struct{})
		releaseFirstEmit := make(chan struct{})
		firstOnce := sync.Once{}

		tb := &toolEventBatcher{
			seen:    make(map[string]*toolEmitState),
			pending: make(map[string]map[string]any),
			now:     func() time.Time { return time.Unix(1700000000, 0) },
			window:  time.Hour,
			stopCh:  make(chan struct{}),
			doneCh:  make(chan struct{}),
		}
		tb.emit = func(m map[string]any) {
			if m["status"] == "in_progress" && m["rawOutput"] == nil {
				firstOnce.Do(func() {
					close(inFirstEmit)
					<-releaseFirstEmit
				})
			}
			mu.Lock()
			emitted = append(emitted, m)
			mu.Unlock()
		}

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			tb.Push(map[string]any{"toolCallId": "t1", "title": "Bash", "status": "in_progress"})
		}()

		<-inFirstEmit
		// Buffered update succeeds on the fast path while first emit is in progress.
		tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawOutput": "chunk-1"})
		// Flush must wait until the first emit finishes so chunk-1 cannot overtake it.
		flushDone := make(chan struct{})
		go func() {
			defer close(flushDone)
			tb.Flush()
		}()
		// Terminal push must also serialize strictly after the in-progress emits.
		completeDone := make(chan struct{})
		go func() {
			defer close(completeDone)
			tb.Push(map[string]any{"toolCallId": "t1", "status": "completed", "rawOutput": "final"})
		}()

		time.Sleep(15 * time.Millisecond)
		close(releaseFirstEmit)
		<-firstDone
		<-flushDone
		<-completeDone

		mu.Lock()
		defer mu.Unlock()
		require.GreaterOrEqual(t, len(emitted), 2)
		require.Equal(t, "in_progress", emitted[0]["status"])
		require.Nil(t, emitted[0]["rawOutput"])
		last := emitted[len(emitted)-1]
		require.Equal(t, "completed", last["status"])
		require.Equal(t, "final", last["rawOutput"])
	})

	t.Run("stress_flush_never_overwrites_completed", func(t *testing.T) {
		for iter := 0; iter < 50; iter++ {
			var mu sync.Mutex
			var emitted []map[string]any
			tb := newToolEventBatcher(func(m map[string]any) {
				// Tiny jitter widens the race window between mu unlock and emit.
				time.Sleep(50 * time.Microsecond)
				mu.Lock()
				emitted = append(emitted, m)
				mu.Unlock()
			})

			stopFlush := make(chan struct{})
			var flusherWG sync.WaitGroup
			flusherWG.Add(1)
			go func() {
				defer flusherWG.Done()
				for {
					select {
					case <-stopFlush:
						return
					default:
						tb.Flush()
					}
				}
			}()

			tb.Push(map[string]any{"toolCallId": "t1", "title": "Bash", "status": "pending"})
			tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawInput": map[string]any{"cmd": "ls"}})
			tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawOutput": "line1"})
			tb.Push(map[string]any{"toolCallId": "t1", "status": "in_progress", "rawOutput": "line1\nline2"})
			tb.Push(map[string]any{"toolCallId": "t1", "status": "completed", "rawOutput": "done"})

			close(stopFlush)
			flusherWG.Wait()
			tb.Close()

			mu.Lock()
			require.NotEmpty(t, emitted)
			seenCompleted := false
			for _, ev := range emitted {
				if seenCompleted {
					t.Fatalf("iter %d: received event %#v after completed", iter, ev)
				}
				if ev["status"] == "completed" {
					seenCompleted = true
					require.Equal(t, "done", ev["rawOutput"])
				}
			}
			require.True(t, seenCompleted, "iter %d: expected completed event", iter)
			mu.Unlock()
		}
	})
}
