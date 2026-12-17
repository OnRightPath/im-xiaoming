package acp

import (
	"context"
	"errors"
	"sync"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/actor"
)

// A prompt owns its stream until both session/prompt and all explicitly
// announced work have settled. Each beginTurn creates a fresh lifecycle.
type turnLifecycle struct {
	mu   sync.Mutex
	work sessionWork
	idle chan struct{}
}

func (l *turnLifecycle) observe(meta map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.work.apply(meta)
	if l.idle != nil && len(l.work.active) == 0 {
		close(l.idle)
		l.idle = nil
	}
}

// The SDK drains notifications preceding the response. Without a positive
// activity signal, end_turn is final. Never infer work from text or tool calls.
func (l *turnLifecycle) finish(ctx context.Context, stop sdk.StopReason, disconnected <-chan struct{}, emit func(actor.StreamEvent)) (string, error) {
	if stop != sdk.StopReasonEndTurn {
		return string(stop), nil
	}
	for {
		l.mu.Lock()
		if len(l.work.active) == 0 {
			reason := l.work.pauseReason
			l.mu.Unlock()
			if reason == "" {
				reason = string(stop)
			}
			return reason, ctx.Err()
		}
		idle := make(chan struct{})
		l.idle = idle
		l.mu.Unlock()

		if emit != nil {
			emit(actor.StreamEvent{Type: "background"})
			emit = nil
		}
		select {
		case <-idle:
			// Recheck in case another task started before we woke up.
		case <-ctx.Done():
			return "", ctx.Err()
		case <-disconnected:
			return "", errors.New("ACP disconnected during background execution")
		}
	}
}
