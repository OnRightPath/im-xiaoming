package journal

import (
	"encoding/json"
	"time"
)

// EventKind identifies every immutable fact recorded in a tenant's Event Journal.
type EventKind string

const (
	// Workspace lifecycle & mutations
	EventWorkspaceRegistered  EventKind = "workspace.registered"
	EventWorkspaceUpdated     EventKind = "workspace.updated"
	EventWorkspaceDeleted     EventKind = "workspace.deleted"
	EventWorkspaceFileMutated EventKind = "workspace.file.mutated"

	// Thread lifecycle
	EventThreadCreated EventKind = "thread.created"
	EventThreadForked  EventKind = "thread.forked"
	EventThreadUpdated EventKind = "thread.updated"
	EventThreadDeleted EventKind = "thread.deleted"

	// Turn execution stream (user, direct agent, group agent, or subagent)
	EventTurnUserMessage       EventKind = "turn.user_message"
	EventTurnStarted           EventKind = "turn.started"
	EventTurnBackground        EventKind = "turn.background"
	EventTurnTextDelta         EventKind = "turn.text_delta"
	EventTurnThoughtDelta      EventKind = "turn.thought_delta"
	EventTurnToolEvent         EventKind = "turn.tool"
	EventTurnPatch             EventKind = "turn.patch"
	EventTurnPlanUpdated       EventKind = "turn.plan"
	EventTurnContextUpdated    EventKind = "turn.context"
	EventTurnPermissionAsked   EventKind = "turn.permission.requested"
	EventTurnPermissionDecided EventKind = "turn.permission.resolved"
	EventTurnCompleted         EventKind = "turn.completed"
	EventTurnInterrupted       EventKind = "turn.interrupted"
	EventTurnDeleted           EventKind = "turn.deleted"
	EventTurnQueued            EventKind = "turn.queued"
	EventTurnQueuePopped       EventKind = "turn.queue_popped"
	EventTurnQueueRevised      EventKind = "turn.queue_revised"
	EventTurnQueuePrioritized  EventKind = "turn.queue_prioritized"
	EventTurnQueueCleared      EventKind = "turn.queue_cleared"

	// Snapshot-native workspace facts
	EventSnapshotCreated  EventKind = "snapshot.created"
	EventSnapshotRestored EventKind = "snapshot.restored"

	// Unified Artifact + Anchor + SideThread collaboration facts
	EventArtifactUpserted EventKind = "artifact.upserted"
	EventAnchorCreated    EventKind = "anchor.created"
	EventAnchorUpdated    EventKind = "anchor.updated"
	EventAnchorReplied    EventKind = "anchor.replied"
	EventAnchorDeleted    EventKind = "anchor.deleted"

	// Non-linear Scratchpad (Idea Inbox) facts
	EventScratchCreated EventKind = "scratch.created"
	EventScratchUpdated EventKind = "scratch.updated"
	EventScratchDeleted EventKind = "scratch.deleted"

	// Vibe Learning facts projected on top of Artifacts
	EventLearnTopicUpserted   EventKind = "learn.topic.upserted"
	EventLearnRetellLogged    EventKind = "learn.retell.logged"
	EventLearnGraphRevised    EventKind = "learn.graph.revised"
	EventLearnPracticeChanged EventKind = "learn.practice.changed"
	EventLearnEpisodeChanged  EventKind = "learn.episode.changed"

	// Usage & governance facts
	EventUsageRecorded EventKind = "usage.recorded"

	// Scheduled task status notifications (lightweight live UI signal)
	EventAgendaItemSaved         EventKind = "agenda.item.saved"
	EventAgendaOccurrenceChanged EventKind = "agenda.occurrence.changed"
	EventAgendaItemDeleted       EventKind = "agenda.item.deleted"
	EventAgendaRunClaimed        EventKind = "agenda.run.claimed"
	EventAgendaRunBound          EventKind = "agenda.run.bound"
	EventAgendaRunFinished       EventKind = "agenda.run.finished"
	EventAgendaItemImported      EventKind = "agenda.item.imported"
	EventAgendaItemReturned      EventKind = "agenda.item.returned"
	EventScheduleUpdated         EventKind = "schedule.updated"

	// Control frame emitted over WebSocket stream when a subscriber must resync.
	EventControlResync EventKind = "__resync__"

	// Share control frames emitted over WebSocket stream (seq = 0, not persisted to tenant journal).
	EventShareGranted        EventKind = "share.granted"
	EventShareUpdated        EventKind = "share.updated"
	EventShareRevoked        EventKind = "share.revoked"
	EventShareSummaryUpdated EventKind = "share.summary.updated"
	EventControlSharedResync EventKind = "__shared_resync__"

	// Contact consent control frames emitted over WebSocket stream (seq = 0, not persisted to tenant journal).
	EventContactRequested EventKind = "contact.requested"
	EventContactAccepted  EventKind = "contact.accepted"
	EventContactRejected  EventKind = "contact.rejected"
	EventContactRemoved   EventKind = "contact.removed"
)

// Event is the atomic, immutable unit persisted in a tenant Journal and streamed to clients.
type Event struct {
	Seq         uint64          `json:"seq"`
	ID          string          `json:"id"`
	Kind        EventKind       `json:"kind"`
	OwnerUserID int64           `json:"ownerUserId,omitempty"`
	WorkspaceID string          `json:"workspaceId,omitempty"`
	ThreadID    string          `json:"threadId,omitempty"`
	TurnID      string          `json:"turnId,omitempty"`
	ActorID     string          `json:"actorId,omitempty"`
	Payload     json.RawMessage `json:"payload"`
	Timestamp   time.Time       `json:"ts"`
}
