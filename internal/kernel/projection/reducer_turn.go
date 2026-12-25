package projection

import (
	"encoding/json"
	"strings"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/pkg/askquestion"
)

func (s *TenantState) applyTurnDeletedLocked(ev journal.Event) {
	s.lastRemoval = ev.Seq
	var p struct {
		TurnIDs []string `json:"turnIds"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	removeSet := make(map[string]struct{}, len(p.TurnIDs)+1)
	for _, id := range p.TurnIDs {
		if id != "" {
			removeSet[id] = struct{}{}
		}
	}
	if ev.TurnID != "" {
		removeSet[ev.TurnID] = struct{}{}
	}
	if len(removeSet) == 0 {
		return
	}
	if turns := s.Turns[ev.ThreadID]; len(turns) > 0 {
		kept := make([]*TurnView, 0, len(turns))
		for _, t := range turns {
			if _, drop := removeSet[t.ID]; drop {
				delete(s.turnByID, t.ID)
				continue
			}
			kept = append(kept, t)
		}
		s.Turns[ev.ThreadID] = kept
	}
	if pendingID, ok := s.awaitingStart[ev.ThreadID]; ok {
		if _, drop := removeSet[pendingID]; drop {
			delete(s.awaitingStart, ev.ThreadID)
		}
	}
	if th := s.Threads[ev.ThreadID]; th != nil {
		// Reset external ACP session IDs so the next turn rebuilds clean context without deleted turns.
		th.ACPSessionID = ""
		th.ACPSessions = map[string]string{}
		running := false
		for _, t := range s.Turns[ev.ThreadID] {
			if t.Status == "streaming" {
				running = true
				break
			}
		}
		th.Running = running
		th.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyTurnUserMessageLocked(ev journal.Event) {
	if _, exists := s.turnByID[ev.TurnID]; exists && ev.TurnID != "" {
		return
	}
	var p UserMessage
	_ = json.Unmarshal(ev.Payload, &p)
	if !p.Unresolved {
		p.IsolatedTargets = s.Threads[ev.ThreadID].restoreTargets(p.IsolatedTargets, p.Content)
	}
	turn := &TurnView{
		ID:                ev.TurnID,
		CreatedSeq:        ev.Seq,
		Revision:          ev.Seq,
		WorkspaceID:       ev.WorkspaceID,
		ThreadID:          ev.ThreadID,
		Role:              "user",
		PracticeAgent:     p.PracticeAgent,
		PracticeWorkspace: p.PracticeWorkspace,
		AccessID:          p.AccessID,
		IsolatedTargets:   p.IsolatedTargets,
		ActorID:           ev.ActorID,
		SenderUserID:      p.SenderUserID,
		SenderUsername:    p.SenderUsername,
		SenderName:        p.SenderName,
		HumanOnly:         p.HumanOnly,
		Content:           p.Content,
		Status:            "done",
		CreatedAt:         ev.Timestamp,
	}
	s.Turns[ev.ThreadID] = append(s.Turns[ev.ThreadID], turn)
	s.turnByID[turn.ID] = turn
	if p.AwaitingStart && ev.ThreadID != "" && ev.TurnID != "" {
		if s.awaitingStart == nil {
			s.awaitingStart = make(map[string]string)
		}
		s.awaitingStart[ev.ThreadID] = ev.TurnID
	} else if !p.HumanOnly && ev.ThreadID != "" {
		delete(s.awaitingStart, ev.ThreadID)
	}
	if th := s.Threads[ev.ThreadID]; th != nil {
		th.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyTurnStartedLocked(ev journal.Event) {
	if _, exists := s.turnByID[ev.TurnID]; exists && ev.TurnID != "" {
		return
	}
	delete(s.awaitingStart, ev.ThreadID)
	s.addAssistantTurn(ev)
	if th := s.Threads[ev.ThreadID]; th != nil {
		th.Running = true
		th.UpdatedAt = ev.Timestamp
	}
}

func (s *TenantState) applyTurnDeltaLocked(ev journal.Event) {
	turn := s.turnByID[ev.TurnID]
	if turn == nil || turn.Status != "streaming" || turn.ThreadID != ev.ThreadID {
		return
	}
	var p struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(ev.Payload, &p) != nil || p.Text == "" {
		return
	}
	if ev.Kind == journal.EventTurnTextDelta {
		turn.appendDelta("text", ev.Seq, p.Text)
		turn.Revision = ev.Seq
	} else {
		turn.appendDelta("thought", ev.Seq, p.Text)
	}
}

func (s *TenantState) applyTurnToolEventLocked(ev journal.Event) {
	turn := s.turnByID[ev.TurnID]
	if turn == nil {
		return
	}
	var toolEvent ToolEvent
	_ = json.Unmarshal(ev.Payload, &toolEvent)
	toolIndex := -1
	for i := range turn.Tools {
		if turn.Tools[i].ToolCallID == toolEvent.ToolCallID {
			mergeToolView(&turn.Tools[i], toolEvent)
			toolIndex = i
			break
		}
	}
	if toolIndex < 0 {
		var merged ToolView
		mergeToolView(&merged, toolEvent)
		turn.Tools = append(turn.Tools, merged)
		toolIndex = len(turn.Tools) - 1
		recordTurnToolBlock(turn, toolEvent.ToolCallID)
	}
	merged := turn.Tools[toolIndex]
	if askquestion.IsToolName(merged.Title, merged.Kind) && toolEvent.RawInput != nil {
		if cards := deriveAskCardsFromTool(s.Turns[ev.ThreadID], turn, merged, toolEvent.RawInput); len(cards) > 0 {
			turn.AskCards = cards
		}
	}
	var titleTruncated bool
	turn.Tools[toolIndex].Title, titleTruncated = compactToolTitle(turn.Tools[toolIndex].Title)
	turn.Tools[toolIndex].HasDetails = turn.Tools[toolIndex].HasDetails || titleTruncated
}

func (s *TenantState) applyTurnBackgroundLocked(ev journal.Event) {
	if turn := s.turnByID[ev.TurnID]; turn != nil && turn.Status == "streaming" {
		turn.Background = true
	}
}

func (s *TenantState) applyTurnContextUpdatedLocked(ev journal.Event) {
	if turn := s.turnByID[ev.TurnID]; turn != nil && turn.Status == "streaming" {
		var usage struct {
			Size int64 `json:"contextSize"`
			Used int64 `json:"contextUsed"`
		}
		if json.Unmarshal(ev.Payload, &usage) == nil && (usage.Size > 0 || usage.Used > 0) {
			turn.ContextSize, turn.ContextUsed = usage.Size, usage.Used
		}
	}
}

func (s *TenantState) applyTurnPlanUpdatedLocked(ev journal.Event) {
	if turn := s.turnByID[ev.TurnID]; turn != nil {
		var steps []PlanStep
		_ = json.Unmarshal(ev.Payload, &steps)
		turn.Plan = steps
	}
}

func (s *TenantState) applyTurnPermissionAskedLocked(ev journal.Event) {
	if thread := s.Threads[ev.ThreadID]; thread != nil && thread.ScheduledJobID != "" {
		s.agenda.Permission(ev.Seq, ev.ThreadID, ev.TurnID, ev.Payload, true)
	}
	if turn := s.turnByID[ev.TurnID]; turn != nil {
		var pv PermissionView
		_ = json.Unmarshal(ev.Payload, &pv)
		pv.Status = "pending"
		if pv.TriggeredByUserID == 0 && turn.TriggeredByUserID != 0 {
			pv.TriggeredByUserID = turn.TriggeredByUserID
		}
		if pv.TriggeredByName == "" && turn.TriggeredByName != "" {
			pv.TriggeredByName = turn.TriggeredByName
		}
		exists := false
		if pv.RequestID != "" {
			for _, existing := range turn.Permissions {
				if existing.RequestID == pv.RequestID {
					exists = true
					break
				}
			}
		}
		if !exists {
			turn.Permissions = append(turn.Permissions, pv)
			recordTurnPermissionBlock(turn, pv.RequestID)
		}
	}
}

func (s *TenantState) applyTurnPermissionDecidedLocked(ev journal.Event) {
	if thread := s.Threads[ev.ThreadID]; thread != nil && thread.ScheduledJobID != "" {
		s.agenda.Permission(ev.Seq, ev.ThreadID, ev.TurnID, ev.Payload, false)
	}
	if turn := s.turnByID[ev.TurnID]; turn != nil {
		var p struct {
			Project          *policy.ProjectSelection `json:"project,omitempty"`
			RequestID        string                   `json:"requestId"`
			OptionID         string                   `json:"optionId"`
			Title            string                   `json:"title,omitempty"`
			ToolCall         string                   `json:"toolCallId,omitempty"`
			Auto             bool                     `json:"auto,omitempty"`
			ResolvedByUserID int64                    `json:"resolvedByUserId,omitempty"`
			ResolvedByName   string                   `json:"resolvedByName,omitempty"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		denied := p.OptionID == "" || strings.HasPrefix(p.OptionID, "reject")
		status := "approved"
		if denied {
			status = "denied"
		}
		matched := false
		for i := range turn.Permissions {
			if turn.Permissions[i].RequestID == p.RequestID {
				turn.Permissions[i].Decision = p.OptionID
				turn.Permissions[i].Project = p.Project
				turn.Permissions[i].Status = status
				if p.ResolvedByUserID != 0 {
					turn.Permissions[i].ResolvedByUserID = p.ResolvedByUserID
				}
				if p.ResolvedByName != "" {
					turn.Permissions[i].ResolvedByName = p.ResolvedByName
				}
				matched = true
			}
		}
		if !matched && p.Auto && p.RequestID != "" {
			turn.Permissions = append(turn.Permissions, PermissionView{
				RequestID:         p.RequestID,
				ToolCallID:        p.ToolCall,
				Title:             p.Title,
				Status:            status,
				Decision:          p.OptionID,
				TriggeredByUserID: turn.TriggeredByUserID,
				TriggeredByName:   turn.TriggeredByName,
				ResolvedByUserID:  p.ResolvedByUserID,
				ResolvedByName:    p.ResolvedByName,
			})
			recordTurnPermissionBlock(turn, p.RequestID)
		}
	}
}

func (s *TenantState) applyTurnCompletedOrInterruptedLocked(ev journal.Event) {
	// A late completion for a previous turn must not clear a new pending send.
	// Started turns consumed their marker at turn.started.
	var p struct {
		RecoveryForTurnID string  `json:"recoveryForTurnId"`
		StartFailed       bool    `json:"startFailed"`
		Status            string  `json:"status"`
		AskCards          any     `json:"askCards,omitempty"`
		InputTokens       int64   `json:"inputTokens"`
		CostSource        string  `json:"costSource"`
		CachedReadTokens  int64   `json:"cachedReadTokens"`
		TokensReported    bool    `json:"tokensReported"`
		OutputTokens      int64   `json:"outputTokens"`
		ContextSize       int64   `json:"contextSize"`
		ContextUsed       int64   `json:"contextUsed"`
		CostUSD           float64 `json:"costUsd"`
		DurationMs        int64   `json:"durationMs"`
		Error             string  `json:"error,omitempty"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	// Only a failed start can create a reply here. A deleted turn must stay deleted.
	if p.StartFailed && ev.Kind == journal.EventTurnInterrupted && s.turnByID[ev.TurnID] == nil && s.Threads[ev.ThreadID] != nil {
		delete(s.awaitingStart, ev.ThreadID)
		s.addAssistantTurn(ev)
	}
	if p.Status == "" {
		if ev.Kind == journal.EventTurnInterrupted {
			p.Status = "cancelled"
		} else {
			p.Status = "done"
		}
	}
	if turn := s.turnByID[ev.TurnID]; turn != nil {
		turn.Status = p.Status
		turn.Background = false
		if ev.Kind == journal.EventTurnInterrupted && p.RecoveryForTurnID != "" {
			turn.RecoveryForTurnID = p.RecoveryForTurnID
		}
		if ev.Kind == journal.EventTurnInterrupted || p.Status != "done" {
			for i := range turn.Permissions {
				if turn.Permissions[i].Status == "pending" {
					turn.Permissions[i].Status = "cancelled"
				}
			}
		}
		if p.AskCards != nil {
			turn.AskCards = p.AskCards
		}
		if p.Error != "" && turn.textSize("text") == 0 {
			// A synthetic diagnostic has no delta in the journal.
			turn.Blocks = append(turn.Blocks, TurnBlock{Kind: "text", Text: "Error: " + p.Error})
		}
		turn.Revision = ev.Seq
		norm := normalizeUsageMetrics(p.InputTokens, p.CachedReadTokens, p.OutputTokens, p.TokensReported, p.CostSource, p.CostUSD)
		turn.InputTokens = norm.inputTokens
		turn.OutputTokens = norm.outputTokens
		turn.CachedReadTokens = norm.cachedReadTokens
		turn.TokensReported = norm.tokensReported
		turn.CostSource = norm.costSource
		turn.CostUSD = norm.costUSD
		if p.ContextSize > 0 || p.ContextUsed > 0 {
			turn.ContextSize, turn.ContextUsed = p.ContextSize, p.ContextUsed
		}
		turn.DurationMs = p.DurationMs
		s.releaseTurnText(turn)
	}
	if th := s.Threads[ev.ThreadID]; th != nil {
		stillStreaming := false
		for _, t := range s.Turns[ev.ThreadID] {
			if t.Status == "streaming" {
				stillStreaming = true
				break
			}
		}
		th.Running = stillStreaming
		th.UpdatedAt = ev.Timestamp
		if !stillStreaming {
			th.LastCompletedSeq = ev.Seq
			ts := ev.Timestamp
			th.LastCompletedAt = &ts
			th.LastCompletedStatus = p.Status
		}
	}
}

func (s *TenantState) applyTurnQueuedLocked(ev journal.Event) {
	if th := s.Threads[ev.ThreadID]; th != nil {
		var q QueueItem
		_ = json.Unmarshal(ev.Payload, &q)
		q.IsolatedTargets = th.restoreTargets(q.IsolatedTargets, q.Content)
		th.Queue = append(th.Queue, q)
	}
}

func (s *TenantState) applyTurnQueuePoppedLocked(ev journal.Event) {
	if th := s.Threads[ev.ThreadID]; th != nil && len(th.Queue) > 0 {
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.ID != "" {
			for i, item := range th.Queue {
				if item.ID == p.ID {
					th.Queue = append(th.Queue[:i], th.Queue[i+1:]...)
					break
				}
			}
		} else {
			th.Queue = th.Queue[1:]
		}
	}
}

func (s *TenantState) applyTurnQueueRevisedLocked(ev journal.Event) {
	var revised struct {
		Items []QueueItem `json:"items"`
	}
	if th := s.Threads[ev.ThreadID]; th != nil && json.Unmarshal(ev.Payload, &revised) == nil && len(revised.Items) > 0 {
		th.restoreQueueTargets(revised.Items)
		th.Queue = revised.Items
	}
}

func (s *TenantState) applyTurnQueuePrioritizedLocked(ev journal.Event) {
	if th := s.Threads[ev.ThreadID]; th != nil && len(th.Queue) > 1 {
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.ID != "" {
			for i, item := range th.Queue {
				if item.ID == p.ID {
					if i > 0 {
						updated := make([]QueueItem, 0, len(th.Queue))
						updated = append(updated, item)
						updated = append(updated, th.Queue[:i]...)
						updated = append(updated, th.Queue[i+1:]...)
						th.Queue = updated
					}
					break
				}
			}
		}
	}
}

func (s *TenantState) applyTurnQueueClearedLocked(ev journal.Event) {
	if th := s.Threads[ev.ThreadID]; th != nil {
		th.Queue = []QueueItem{}
	}
}

func (s *TenantState) applyTurnPatchLocked(ev journal.Event) {
	if turn := s.turnByID[ev.TurnID]; turn != nil && turn.ThreadID == ev.ThreadID && turn.WorkspaceID == ev.WorkspaceID {
		var view projectbroker.View
		if json.Unmarshal(ev.Payload, &view) == nil && view.ID != "" {
			turn.Patch = &view
		}
	}
}

// deriveAskCardsFromTool extracts canonical askquestion items from a turn's
// native ask-question tool calls, skipping any toolCallId that already appeared
// in an earlier turn of the same thread (e.g. Antigravity ACP closing out a
// prior turn's pending ask_question call after the user replies).
func deriveAskCardsFromTool(threadTurns []*TurnView, current *TurnView, tool ToolView, rawInput any) []askquestion.Item {
	if !askquestion.IsToolName(tool.Title, tool.Kind) {
		return nil
	}
	priorIDs := map[string]bool{}
	for _, t := range threadTurns {
		if t.ID == current.ID {
			break
		}
		if t.ActorID != current.ActorID {
			continue
		}
		for _, tool := range t.Tools {
			if tool.ToolCallID != "" && askquestion.IsToolName(tool.Title, tool.Kind) {
				priorIDs[tool.ToolCallID] = true
			}
		}
	}
	if tool.ToolCallID != "" && priorIDs[tool.ToolCallID] {
		return nil
	}
	return askquestion.NormalizeRaw(rawInput)
}

func (s *TenantState) addAssistantTurn(ev journal.Event) {
	var p struct {
		IsolatedUserTurn  string `json:"isolatedUserTurn"`
		ActorName         string `json:"actorName"`
		Model             string `json:"model"`
		TriggeredByUserID int64  `json:"triggeredByUserId"`
		TriggeredByName   string `json:"triggeredByName"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	turn := &TurnView{
		IsolatedUserTurn:  p.IsolatedUserTurn,
		ID:                ev.TurnID,
		CreatedSeq:        ev.Seq,
		Revision:          ev.Seq,
		WorkspaceID:       ev.WorkspaceID,
		ThreadID:          ev.ThreadID,
		Role:              "assistant",
		ActorID:           ev.ActorID,
		ActorName:         p.ActorName,
		TriggeredByUserID: p.TriggeredByUserID,
		TriggeredByName:   p.TriggeredByName,
		Model:             p.Model,
		Status:            "streaming",
		CreatedAt:         ev.Timestamp,
	}
	s.Turns[ev.ThreadID] = append(s.Turns[ev.ThreadID], turn)
	s.turnByID[turn.ID] = turn
}

// phaseSeparator guarantees a clean blank-line boundary when a new phase block starts
// after an intervening tool/thought/permission so legacy flat Content/Thinking strings
// never glue headings or lists onto the previous sentence.
func phaseSeparator(existing, incoming string) string {
	if existing == "" || incoming == "" {
		return ""
	}
	trailing := 0
	for i := len(existing) - 1; i >= 0 && existing[i] == '\n'; i-- {
		trailing++
		if trailing >= 2 {
			break
		}
	}
	leading := 0
	for i := 0; i < len(incoming) && incoming[i] == '\n'; i++ {
		leading++
		if leading >= 2 {
			break
		}
	}
	switch 2 - (trailing + leading) {
	case 2:
		return "\n\n"
	case 1:
		return "\n"
	default:
		return ""
	}
}

func recordTurnToolBlock(turn *TurnView, toolCallID string) {
	if toolCallID == "" {
		return
	}
	n := len(turn.Blocks)
	if n > 0 && turn.Blocks[n-1].Kind == "tool_group" {
		for _, id := range turn.Blocks[n-1].ToolCallIDs {
			if id == toolCallID {
				return
			}
		}
		turn.Blocks[n-1].ToolCallIDs = append(turn.Blocks[n-1].ToolCallIDs, toolCallID)
		return
	}
	turn.Blocks = append(turn.Blocks, TurnBlock{Kind: "tool_group", ToolCallIDs: []string{toolCallID}})
}

func recordTurnPermissionBlock(turn *TurnView, requestID string) {
	if requestID == "" {
		return
	}
	for _, b := range turn.Blocks {
		if b.Kind == "permission" && b.RequestID == requestID {
			return
		}
	}
	turn.Blocks = append(turn.Blocks, TurnBlock{Kind: "permission", RequestID: requestID})
}
