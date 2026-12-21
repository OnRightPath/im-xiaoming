package actor

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const (
	deltaFlushInterval = 120 * time.Millisecond
	deltaFlushBytes    = 512
	toolThrottleWindow = 120 * time.Millisecond
)

// lockedBuilder is a concurrency-safe string accumulator for streaming outputs.
type lockedBuilder struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *lockedBuilder) WriteString(s string) {
	b.mu.Lock()
	b.sb.WriteString(s)
	b.mu.Unlock()
}

func (b *lockedBuilder) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.String()
}

// deltaBatcher coalesces high-frequency text/thought token deltas with a background periodic
// flush timer. emitMu strictly serializes drain+emit so concurrent flushes can never reorder chunks.
type deltaBatcher struct {
	emitMu      sync.Mutex
	mu          sync.Mutex
	textBuf     strings.Builder
	thoughtBuf  strings.Builder
	emitText    func(string)
	emitThought func(string)
	stopCh      chan struct{}
	doneCh      chan struct{}
	closeOnce   sync.Once
}

func newDeltaBatcher(emitText, emitThought func(string)) *deltaBatcher {
	b := &deltaBatcher{
		emitText:    emitText,
		emitThought: emitThought,
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
	go b.flushLoop()
	return b
}

func (b *deltaBatcher) flushLoop() {
	defer close(b.doneCh)
	ticker := time.NewTicker(deltaFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-b.stopCh:
			b.Flush()
			return
		case <-ticker.C:
			b.Flush()
		}
	}
}

func (b *deltaBatcher) AddText(s string) {
	if s == "" {
		return
	}
	b.mu.Lock()
	needSwitchFlush := b.thoughtBuf.Len() > 0
	b.mu.Unlock()
	if needSwitchFlush {
		b.Flush()
	}
	b.mu.Lock()
	b.textBuf.WriteString(s)
	should := b.textBuf.Len() >= deltaFlushBytes
	b.mu.Unlock()
	if should {
		b.Flush()
	}
}

func (b *deltaBatcher) AddThought(s string) {
	if s == "" {
		return
	}
	b.mu.Lock()
	needSwitchFlush := b.textBuf.Len() > 0
	b.mu.Unlock()
	if needSwitchFlush {
		b.Flush()
	}
	b.mu.Lock()
	b.thoughtBuf.WriteString(s)
	should := b.thoughtBuf.Len() >= deltaFlushBytes
	b.mu.Unlock()
	if should {
		b.Flush()
	}
}

// Flush drains all buffered text/thought deltas and emits them in strict FIFO order.
// When Flush returns, every previously buffered chunk has already been persisted.
func (b *deltaBatcher) Flush() {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()

	b.mu.Lock()
	text := b.textBuf.String()
	thought := b.thoughtBuf.String()
	b.textBuf.Reset()
	b.thoughtBuf.Reset()
	b.mu.Unlock()

	if thought != "" {
		b.emitThought(thought)
	}
	if text != "" {
		b.emitText(text)
	}
}

// Close stops the background flush timer and flushes any buffered deltas synchronously.
func (b *deltaBatcher) Close() {
	b.closeOnce.Do(func() {
		close(b.stopCh)
		<-b.doneCh
	})
}

type toolEmitState struct {
	title     string
	kind      string
	status    string
	rawInput  string
	rawOutput string
	lastEmit  time.Time
}

// toolEventBatcher deduplicates identical no-op tool updates (e.g. Kimi ACP emitting
// repeated empty in_progress notifications per streamed argument token) and coalesces
// high-frequency in_progress payload updates within toolThrottleWindow while immediately
// emitting first-seen calls, status/title transitions, first rawInput, and terminal states.
type toolEventBatcher struct {
	emitMu    sync.Mutex
	mu        sync.Mutex
	seen      map[string]*toolEmitState
	pending   map[string]map[string]any
	order     []string
	emit      func(map[string]any)
	now       func() time.Time
	window    time.Duration
	stopCh    chan struct{}
	doneCh    chan struct{}
	closeOnce sync.Once
}

func newToolEventBatcher(emit func(map[string]any)) *toolEventBatcher {
	tb := &toolEventBatcher{
		seen:    make(map[string]*toolEmitState),
		pending: make(map[string]map[string]any),
		emit:    emit,
		now:     time.Now,
		window:  toolThrottleWindow,
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	go tb.flushLoop()
	return tb
}

func (tb *toolEventBatcher) flushLoop() {
	defer close(tb.doneCh)
	ticker := time.NewTicker(tb.window)
	defer ticker.Stop()
	for {
		select {
		case <-tb.stopCh:
			tb.Flush()
			return
		case <-ticker.C:
			tb.Flush()
		}
	}
}

func canonicalToolField(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func isIntermediateToolStatus(status string) bool {
	return status == "" || status == "in_progress" || status == "pending"
}

func cloneToolMap(m map[string]any) map[string]any {
	cp := make(map[string]any, len(m))
	for k, v := range m {
		if (k == "rawInput" || k == "rawOutput") && v == nil {
			continue
		}
		cp[k] = v
	}
	return cp
}

func mergeToolMap(dst, src map[string]any) map[string]any {
	if dst == nil {
		return cloneToolMap(src)
	}
	for k, v := range src {
		if (k == "rawInput" || k == "rawOutput") && v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" && (k == "title" || k == "kind" || k == "status") {
			continue
		}
		dst[k] = v
	}
	return dst
}

// Push accepts a tool_call / tool_update payload, dropping exact duplicates and
// coalescing rapid in_progress updates.
func (tb *toolEventBatcher) Push(m map[string]any) {
	if m == nil {
		return
	}
	id, _ := m["toolCallId"].(string)
	if id == "" {
		tb.emitMu.Lock()
		defer tb.emitMu.Unlock()
		tb.emit(cloneToolMap(m))
		return
	}

	title, _ := m["title"].(string)
	kind, _ := m["kind"].(string)
	status, _ := m["status"].(string)
	rawIn, hasIn := canonicalToolField(m["rawInput"])
	rawOut, hasOut := canonicalToolField(m["rawOutput"])

	// Fast path for no-op duplicates and buffered intermediate updates: avoids
	// contending on emitMu while another goroutine is inside emit().
	tb.mu.Lock()
	if prev, exists := tb.seen[id]; exists {
		now := tb.now()
		titleChanged := title != "" && title != prev.title
		kindChanged := kind != "" && kind != prev.kind
		statusChanged := status != "" && status != prev.status
		inChanged := hasIn && rawIn != prev.rawInput
		outChanged := hasOut && rawOut != prev.rawOutput

		if !titleChanged && !kindChanged && !statusChanged && !inChanged && !outChanged {
			tb.mu.Unlock()
			return
		}

		firstInput := inChanged && prev.rawInput == ""
		nextStatus := prev.status
		if statusChanged {
			nextStatus = status
		}
		immediate := !isIntermediateToolStatus(nextStatus) ||
			titleChanged ||
			kindChanged ||
			statusChanged ||
			firstInput ||
			now.Sub(prev.lastEmit) >= tb.window

		if !immediate {
			if inChanged {
				prev.rawInput = rawIn
			}
			if outChanged {
				prev.rawOutput = rawOut
			}
			if _, queued := tb.pending[id]; !queued {
				tb.order = append(tb.order, id)
			}
			tb.pending[id] = mergeToolMap(tb.pending[id], m)
			tb.mu.Unlock()
			return
		}
	}
	tb.mu.Unlock()

	// Slow path: acquire emitMu -> mu so state transitions, pending drains, and
	// emission are strictly ordered with concurrent Push() and Flush() calls.
	tb.emitMu.Lock()
	defer tb.emitMu.Unlock()

	tb.mu.Lock()
	now := tb.now()
	prev, exists := tb.seen[id]
	if !exists {
		tb.seen[id] = &toolEmitState{
			title:     title,
			kind:      kind,
			status:    status,
			rawInput:  rawIn,
			rawOutput: rawOut,
			lastEmit:  now,
		}
		payload := cloneToolMap(m)
		tb.mu.Unlock()
		tb.emit(payload)
		return
	}

	titleChanged := title != "" && title != prev.title
	kindChanged := kind != "" && kind != prev.kind
	statusChanged := status != "" && status != prev.status
	inChanged := hasIn && rawIn != prev.rawInput
	outChanged := hasOut && rawOut != prev.rawOutput

	if !titleChanged && !kindChanged && !statusChanged && !inChanged && !outChanged {
		tb.mu.Unlock()
		return
	}

	firstInput := inChanged && prev.rawInput == ""
	if titleChanged {
		prev.title = title
	}
	if kindChanged {
		prev.kind = kind
	}
	if statusChanged {
		prev.status = status
	}
	if inChanged {
		prev.rawInput = rawIn
	}
	if outChanged {
		prev.rawOutput = rawOut
	}

	immediate := !isIntermediateToolStatus(prev.status) ||
		titleChanged ||
		kindChanged ||
		statusChanged ||
		firstInput ||
		now.Sub(prev.lastEmit) >= tb.window

	if !immediate {
		if _, queued := tb.pending[id]; !queued {
			tb.order = append(tb.order, id)
		}
		tb.pending[id] = mergeToolMap(tb.pending[id], m)
		tb.mu.Unlock()
		return
	}

	payload := mergeToolMap(tb.pending[id], m)
	delete(tb.pending, id)
	prev.lastEmit = now
	tb.mu.Unlock()

	tb.emit(payload)
}

// Flush synchronously emits any coalesced pending tool updates in FIFO order.
func (tb *toolEventBatcher) Flush() {
	tb.emitMu.Lock()
	defer tb.emitMu.Unlock()

	tb.mu.Lock()
	if len(tb.pending) == 0 {
		tb.order = tb.order[:0]
		tb.mu.Unlock()
		return
	}
	now := tb.now()
	out := make([]map[string]any, 0, len(tb.pending))
	for _, id := range tb.order {
		if payload, ok := tb.pending[id]; ok {
			out = append(out, payload)
			if st := tb.seen[id]; st != nil {
				st.lastEmit = now
			}
			delete(tb.pending, id)
		}
	}
	tb.order = tb.order[:0]
	tb.mu.Unlock()

	for _, payload := range out {
		tb.emit(payload)
	}
}

// Close stops the background timer and flushes all pending tool updates synchronously.
func (tb *toolEventBatcher) Close() {
	tb.closeOnce.Do(func() {
		close(tb.stopCh)
		<-tb.doneCh
	})
}
