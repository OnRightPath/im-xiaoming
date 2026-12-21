package projection

import (
	"encoding/json"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
)

type normalizedUsage struct {
	inputTokens      int64
	cachedReadTokens int64
	outputTokens     int64
	tokensReported   bool
	costSource       string
	costUSD          float64
}

func normalizeUsageMetrics(inputTokens, cachedReadTokens, outputTokens int64, tokensReported bool, costSource string, costUSD float64) normalizedUsage {
	// Older records have no source or token-validity marker. Keep positive
	// token values unless an explicit legacy correction removed them.
	if !tokensReported && (inputTokens > 0 || outputTokens > 0) {
		tokensReported = true
	}
	if !tokensReported {
		inputTokens, cachedReadTokens, outputTokens = 0, 0, 0
	}
	if costSource != CostReported && costSource != CostEstimated {
		costSource = CostUnavailable
		costUSD = 0
	}
	return normalizedUsage{
		inputTokens:      inputTokens,
		cachedReadTokens: cachedReadTokens,
		outputTokens:     outputTokens,
		tokensReported:   tokensReported,
		costSource:       costSource,
		costUSD:          costUSD,
	}
}

// applyEventLocked is the single deterministic state reducer shared by replay and live stream.
func (s *TenantState) applyEventLocked(ev journal.Event) {
	if ev.Seq > s.LastSeq {
		s.LastSeq = ev.Seq
	}
	switch ev.Kind {
	case journal.EventAgendaItemSaved,
		journal.EventAgendaOccurrenceChanged,
		journal.EventAgendaItemDeleted,
		journal.EventAgendaRunClaimed,
		journal.EventAgendaRunBound,
		journal.EventAgendaRunFinished,
		journal.EventAgendaItemImported,
		journal.EventAgendaItemReturned:
		s.applyAgendaEventLocked(ev)

	case journal.EventWorkspaceRegistered:
		s.applyWorkspaceRegisteredLocked(ev)
	case journal.EventWorkspaceUpdated:
		s.applyWorkspaceUpdatedLocked(ev)
	case journal.EventWorkspaceDeleted:
		delete(s.Workspaces, ev.WorkspaceID)

	case journal.EventThreadCreated, journal.EventThreadForked:
		s.applyThreadCreatedOrForkedLocked(ev)
	case journal.EventThreadUpdated:
		s.applyThreadUpdatedLocked(ev)
	case journal.EventThreadDeleted:
		s.applyThreadDeletedLocked(ev)

	case journal.EventTurnDeleted:
		s.applyTurnDeletedLocked(ev)
	case journal.EventTurnUserMessage:
		s.applyTurnUserMessageLocked(ev)
	case journal.EventTurnStarted:
		s.applyTurnStartedLocked(ev)
	case journal.EventTurnTextDelta, journal.EventTurnThoughtDelta:
		s.applyTurnDeltaLocked(ev)
	case journal.EventTurnToolEvent:
		s.applyTurnToolEventLocked(ev)
	case journal.EventTurnBackground:
		s.applyTurnBackgroundLocked(ev)
	case journal.EventTurnContextUpdated:
		s.applyTurnContextUpdatedLocked(ev)
	case journal.EventTurnPlanUpdated:
		s.applyTurnPlanUpdatedLocked(ev)
	case journal.EventTurnPermissionAsked:
		s.applyTurnPermissionAskedLocked(ev)
	case journal.EventTurnPermissionDecided:
		s.applyTurnPermissionDecidedLocked(ev)
	case journal.EventTurnCompleted, journal.EventTurnInterrupted:
		s.applyTurnCompletedOrInterruptedLocked(ev)
	case journal.EventTurnQueued:
		s.applyTurnQueuedLocked(ev)
	case journal.EventTurnQueuePopped:
		s.applyTurnQueuePoppedLocked(ev)
	case journal.EventTurnQueueRevised:
		s.applyTurnQueueRevisedLocked(ev)
	case journal.EventTurnQueuePrioritized:
		s.applyTurnQueuePrioritizedLocked(ev)
	case journal.EventTurnQueueCleared:
		s.applyTurnQueueClearedLocked(ev)
	case journal.EventTurnPatch:
		s.applyTurnPatchLocked(ev)

	case journal.EventSnapshotCreated:
		s.applySnapshotCreatedLocked(ev)

	case journal.EventArtifactUpserted:
		s.applyArtifactUpsertedLocked(ev)
	case journal.EventAnchorCreated:
		s.applyAnchorCreatedLocked(ev)
	case journal.EventAnchorUpdated:
		s.applyAnchorUpdatedLocked(ev)
	case journal.EventAnchorReplied:
		s.applyAnchorRepliedLocked(ev)
	case journal.EventAnchorDeleted:
		s.applyAnchorDeletedLocked(ev)
	case journal.EventScratchCreated:
		s.applyScratchCreatedLocked(ev)
	case journal.EventScratchUpdated:
		s.applyScratchUpdatedLocked(ev)
	case journal.EventScratchDeleted:
		s.applyScratchDeletedLocked(ev)

	case journal.EventLearnTopicUpserted:
		s.applyLearnTopicUpsertedLocked(ev)
	case journal.EventLearnRetellLogged:
		s.applyLearnRetellLoggedLocked(ev)
	case journal.EventUsageRecorded:
		s.applyUsageRecordedLocked(ev)
	}
}

func (s *TenantState) applyAgendaEventLocked(ev journal.Event) {
	var fact agenda.Fact
	if json.Unmarshal(ev.Payload, &fact) == nil {
		s.agenda.Apply(ev.Seq, fact)
	}
}

func (s *TenantState) applyWorkspaceRegisteredLocked(ev journal.Event) {
	var p struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Path     string `json:"path"`
		Archived bool   `json:"archived,omitempty"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if p.ID != "" {
		s.Workspaces[p.ID] = &WorkspaceView{
			ID:        p.ID,
			Name:      p.Name,
			Path:      p.Path,
			Archived:  p.Archived,
			CreatedAt: ev.Timestamp,
		}
	}
}

func (s *TenantState) applyWorkspaceUpdatedLocked(ev journal.Event) {
	w := s.Workspaces[ev.WorkspaceID]
	if w == nil {
		return
	}
	var patch map[string]any
	_ = json.Unmarshal(ev.Payload, &patch)
	if v, ok := patch["name"].(string); ok && strings.TrimSpace(v) != "" {
		w.Name = strings.TrimSpace(v)
	}
	if v, ok := patch["archived"].(bool); ok {
		w.Archived = v
	}
}

func (s *TenantState) applySnapshotCreatedLocked(ev journal.Event) {
	var snap SnapshotView
	_ = json.Unmarshal(ev.Payload, &snap)
	if snap.WorkspaceID == "" {
		snap.WorkspaceID = ev.WorkspaceID
	}
	snap.CreatedAt = ev.Timestamp
	s.Snapshots = append(s.Snapshots, &snap)
	if len(s.Snapshots) > maxRetainedSnapshots {
		s.Snapshots = append([]*SnapshotView(nil), s.Snapshots[len(s.Snapshots)-maxRetainedSnapshots:]...)
	}
	if turn := s.turnByID[snap.TurnID]; turn != nil {
		turn.Snapshot = &snap
	}
}

func (s *TenantState) applyLearnTopicUpsertedLocked(ev journal.Event) {
	var t LearnTopicView
	_ = json.Unmarshal(ev.Payload, &t)
	t.UpdatedAt = ev.Timestamp
	if existing, ok := s.LearnTopics[t.ID]; ok && len(t.RetellHistory) == 0 {
		t.RetellHistory = existing.RetellHistory
	}
	s.LearnTopics[t.ID] = &t
}

func (s *TenantState) applyLearnRetellLoggedLocked(ev journal.Event) {
	var p struct {
		TopicID      string        `json:"topicId"`
		Attempt      RetellAttempt `json:"attempt"`
		MasteryScore int           `json:"masteryScore"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if t := s.LearnTopics[p.TopicID]; t != nil {
		p.Attempt.CreatedAt = ev.Timestamp
		t.RetellHistory = append(t.RetellHistory, p.Attempt)
		t.MasteryScore = p.MasteryScore
		t.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyUsageRecordedLocked(ev journal.Event) {
	var u UsageEntry
	_ = json.Unmarshal(ev.Payload, &u)
	u.Timestamp = ev.Timestamp

	norm := normalizeUsageMetrics(u.InputTokens, u.CachedReadTokens, u.OutputTokens, u.TokensReported, u.CostSource, u.CostUSD)
	u.InputTokens = norm.inputTokens
	u.CachedReadTokens = norm.cachedReadTokens
	u.OutputTokens = norm.outputTokens
	u.TokensReported = norm.tokensReported
	u.CostSource = norm.costSource
	u.CostUSD = norm.costUSD

	if u.CostSource == CostUnavailable {
		s.UsageUnpriced++
	}
	if !u.TokensReported {
		s.UsageUnknownTokens++
	}
	s.UsageTotalCost += u.CostUSD
	if u.TokensReported {
		s.UsageTotalTokens += u.InputTokens + u.OutputTokens
	}
	s.UsageTotalTurns++
	s.RecentUsage = append(s.RecentUsage, u)

	// Prune entries older than 24h so usage memory and window calculations stay bounded.
	if len(s.RecentUsage) > 64 {
		now := ev.Timestamp.UTC()
		if now.IsZero() {
			now = time.Now().UTC()
		}
		cutoff := now.Add(-24 * time.Hour)
		kept := s.RecentUsage[:0]
		for _, item := range s.RecentUsage {
			if !item.Timestamp.Before(cutoff) {
				kept = append(kept, item)
			}
		}
		s.RecentUsage = kept
	}
}
