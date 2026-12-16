package actor

import (
	"context"
	"errors"
	"log/slog"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/pkg/askquestion"
)

// turnJournal binds all events for one actor invocation to the same identity.
type turnJournal struct {
	engine      *journal.Engine
	userID      int64
	workspaceID string
	threadID    string
	turnID      string
	actorID     string
}

func (t turnJournal) event(kind journal.EventKind, payload any) journal.BatchEvent {
	return journal.BatchEvent{
		Kind: kind, WorkspaceID: t.workspaceID, ThreadID: t.threadID,
		TurnID: t.turnID, ActorID: t.actorID, Payload: payload,
	}
}

func (t turnJournal) append(kind journal.EventKind, payload any) error {
	_, err := t.engine.AppendForUser(t.userID, kind, t.workspaceID, t.threadID, t.turnID, t.actorID, payload)
	return err
}

// A failed write leaves the reply incomplete. Publish one small terminal event
// without the failed payload. Never rerun an agent to repair journal state.
func (t turnJournal) interrupt(cause error) {
	t.recordInterruption(cause, false)
}

func (t turnJournal) recordInterruption(cause error, startFailed bool) {
	slog.Error("turn persistence failed", "userID", t.userID, "threadID", t.threadID, "turnID", t.turnID, "err", cause)
	if err := t.append(journal.EventTurnInterrupted, map[string]any{
		"startFailed": startFailed,
		"status":      "error", "error": "无法完整保存本次对话，请检查执行结果。",
	}); err != nil {
		// If storage is offline, startup recovery will close any durable open turn.
		slog.Error("failed to record turn interruption", "userID", t.userID, "turnID", t.turnID, "err", err)
	}
}

func (t turnJournal) fail(cause error) {
	status := "error"
	if errors.Is(cause, context.Canceled) {
		status = "cancelled"
	}
	if err := t.append(journal.EventTurnCompleted, map[string]string{"status": status, "error": cause.Error()}); err != nil {
		t.interrupt(err)
	}
}

// A terminal completion and the corresponding usage must commit together.
func (t turnJournal) complete(status string, usage projection.UsageEntry, contextSize, contextUsed int64, askCards []askquestion.Item) error {
	if status == "" {
		status = "done"
	}
	_, err := t.engine.AppendBatchForUser(t.userID, []journal.BatchEvent{
		t.event(journal.EventTurnCompleted, map[string]any{
			"status": status, "askCards": askCards, "inputTokens": usage.InputTokens,
			"cachedReadTokens": usage.CachedReadTokens, "tokensReported": usage.TokensReported,
			"costSource":   usage.CostSource,
			"outputTokens": usage.OutputTokens, "costUsd": usage.CostUSD, "durationMs": usage.DurationMs,
			"contextSize": contextSize, "contextUsed": contextUsed,
		}),
		t.event(journal.EventUsageRecorded, usage),
	})
	return err
}
