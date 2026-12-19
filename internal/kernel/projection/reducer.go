package projection

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/pkg/askquestion"
)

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
		var fact agenda.Fact
		if json.Unmarshal(ev.Payload, &fact) == nil {
			s.agenda.Apply(ev.Seq, fact)
		}
	case journal.EventWorkspaceRegistered:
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

	case journal.EventWorkspaceUpdated:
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

	case journal.EventWorkspaceDeleted:
		delete(s.Workspaces, ev.WorkspaceID)

	case journal.EventThreadCreated, journal.EventThreadForked:
		var created ThreadFork
		_ = json.Unmarshal(ev.Payload, &created)
		p := &created.ThreadView
		p.Directory = nil
		p.SavedTrees = nil
		p.PendingWrite = ""
		p.GuestPhase = ""
		p.WriteNotice = ""
		if p.ID == "" {
			p.ID = ev.ThreadID
		}
		if p.WorkspaceID == "" {
			p.WorkspaceID = ev.WorkspaceID
		}
		if p.Queue == nil {
			p.Queue = []QueueItem{}
		}
		if p.ACPSessions == nil {
			p.ACPSessions = map[string]string{}
		}
		if p.CreatedAt.IsZero() {
			p.CreatedAt = ev.Timestamp
		}
		if p.UpdatedAt.IsZero() {
			p.UpdatedAt = ev.Timestamp
		}
		p.restoreQueueTargets(p.Queue)
		s.Threads[p.ID] = p
		if ev.Kind == journal.EventThreadForked {
			s.inheritTurns(created, ev.Seq)
		}

	case journal.EventThreadUpdated:
		t := s.Threads[ev.ThreadID]
		if t == nil {
			return
		}
		previous := t.Directory
		defer func() {
			if previous != nil && previous.Tree != "" && (t.Directory == nil || previous.Tree != t.Directory.Tree) {
				t.SavedTrees = append(t.SavedTrees, *previous)
			}
			if t.Directory != nil && t.Directory.Tree != "" {
				t.SavedTrees = slices.DeleteFunc(t.SavedTrees, func(saved DirectoryGrant) bool { return saved.Tree == t.Directory.Tree })
			}
		}()
		var patch map[string]any
		_ = json.Unmarshal(ev.Payload, &patch)
		if _, ok := patch["directory"]; ok {
			var access struct {
				Directory *DirectoryGrant `json:"directory"`
			}
			if json.Unmarshal(ev.Payload, &access) == nil {
				t.Directory = access.Directory
				if access.Directory != nil {
					if assistant := s.turnByID[ev.TurnID]; assistant != nil && assistant.ThreadID == ev.ThreadID {
						if user := s.turnByID[assistant.IsolatedUserTurn]; user != nil && user.ThreadID == ev.ThreadID {
							user.AccessID = access.Directory.ID
						}
					}
				}
			}
		}
		if phase, ok := patch["guestPhase"].(string); ok {
			t.GuestPhase = phase
		}
		if pending, ok := patch["pendingWrite"].(string); ok {
			t.PendingWrite = pending
			t.WriteNotice = ""
		}
		if done, ok := patch["finishedWrite"].(string); ok && done == t.PendingWrite {
			t.PendingWrite = ""
			t.WriteNotice = ""
		}
		if id, ok := patch["recoveringWrite"].(string); ok && id == t.PendingWrite {
			t.WriteNotice, _ = patch["reason"].(string)
		}
		if v, ok := patch["workspaceId"].(string); ok && strings.TrimSpace(v) != "" {
			nextWS := strings.TrimSpace(v)
			if t.WorkspaceID != "" && nextWS != t.WorkspaceID {
				t.Directory = nil
				// Switching workspace invalidates all bound ACP sessions (CWD & mounts changed).
				t.ACPSessionID = ""
				t.ACPSessions = map[string]string{}
			}
			t.WorkspaceID = nextWS
		}
		if v, ok := patch["title"].(string); ok {
			t.Title = v
		}
		if v, ok := patch["agentId"].(string); ok {
			if t.AgentID != v {
				t.Directory = nil
			}
			if t.Kind != "group" && v != "" && t.AgentID != "" && v != t.AgentID {
				// Hot-swap agent: retain the outgoing agent's session under ACPSessions and
				// switch ACPSessionID to the incoming agent's saved session (or empty if first use).
				if t.ACPSessionID != "" {
					if t.ACPSessions == nil {
						t.ACPSessions = map[string]string{}
					}
					if t.ACPSessions[t.AgentID] == "" {
						t.ACPSessions[t.AgentID] = t.ACPSessionID
					}
				}
				t.AgentID = v
				t.ACPSessionID = ""
				if t.ACPSessions != nil {
					t.ACPSessionID = t.ACPSessions[v]
				}
			} else {
				t.AgentID = v
			}
		}
		if v, ok := patch["acpSessionId"].(string); ok {
			if agentID, hasAgent := patch["acpSessionAgentId"].(string); hasAgent && agentID != "" {
				if t.ACPSessions == nil {
					t.ACPSessions = map[string]string{}
				}
				if v == "" {
					delete(t.ACPSessions, agentID)
				} else {
					t.ACPSessions[agentID] = v
				}
				if t.Kind != "group" && agentID == t.AgentID {
					t.ACPSessionID = v
				}
			} else {
				t.ACPSessionID = v
				if t.Kind != "group" && t.AgentID != "" && v != "" {
					if t.ACPSessions == nil {
						t.ACPSessions = map[string]string{}
					}
					t.ACPSessions[t.AgentID] = v
				}
			}
		}
		if m, ok := patch["acpSessions"].(map[string]any); ok {
			if len(m) == 0 {
				t.ACPSessions = map[string]string{}
				if t.Kind != "group" {
					t.ACPSessionID = ""
				}
			} else {
				if t.ACPSessions == nil {
					t.ACPSessions = map[string]string{}
				}
				for k, rawVal := range m {
					if sv, ok := rawVal.(string); ok {
						if sv == "" {
							delete(t.ACPSessions, k)
						} else {
							t.ACPSessions[k] = sv
						}
					}
				}
				if t.Kind != "group" && t.AgentID != "" {
					if sv, exists := t.ACPSessions[t.AgentID]; exists {
						t.ACPSessionID = sv
					}
				}
			}
		}
		if v, ok := patch["model"].(string); ok {
			t.Model = v
		}
		if v, ok := patch["mode"].(string); ok {
			t.Mode = v
		}
		if v, ok := patch["fastMode"].(string); ok {
			t.FastMode = v
		}
		if v, ok := patch["thinkingEffort"].(string); ok {
			t.ThinkingEffort = v
		}
		if v, ok := patch["autoApprove"].(bool); ok {
			t.AutoApprove = v
			t.PermissionProfile = ""
		}
		if v, ok := patch["permissionProfile"].(string); ok {
			t.PermissionProfile = v
		}
		if v, ok := patch["pinned"].(bool); ok {
			t.Pinned = v
		}
		if v, ok := patch["archived"].(bool); ok {
			t.Archived = v
		}
		if v, ok := patch["reviewedSeq"].(float64); ok && v > 0 {
			if uv := uint64(v); uv > t.ReviewedSeq {
				t.ReviewedSeq = uv
			}
		}
		if v, ok := patch["groupMode"].(string); ok {
			t.GroupMode = v
		}
		if v, ok := patch["groupHostId"].(string); ok {
			t.GroupHostID = v
		}
		if rawMembers, ok := patch["groupMembers"].([]any); ok {
			members := make([]string, 0, len(rawMembers))
			for _, item := range rawMembers {
				if ms, ok := item.(string); ok {
					members = append(members, ms)
				}
			}
			t.GroupMembers = members
		}
		if preserve, _ := patch["preserveUpdatedAt"].(bool); !preserve {
			t.UpdatedAt = ev.Timestamp
		}

	case journal.EventThreadDeleted:
		s.lastRemoval = ev.Seq
		if turns := s.Turns[ev.ThreadID]; len(turns) > 0 {
			for _, t := range turns {
				delete(s.turnByID, t.ID)
			}
		}
		delete(s.awaitingStart, ev.ThreadID)
		delete(s.Threads, ev.ThreadID)
		delete(s.Turns, ev.ThreadID)

	case journal.EventTurnDeleted:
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

	case journal.EventTurnUserMessage:
		if _, exists := s.turnByID[ev.TurnID]; exists && ev.TurnID != "" {
			return
		}
		var p UserMessage
		_ = json.Unmarshal(ev.Payload, &p)
		if !p.Unresolved {
			p.IsolatedTargets = s.Threads[ev.ThreadID].restoreTargets(p.IsolatedTargets, p.Content)
		}
		turn := &TurnView{
			ID:            ev.TurnID,
			CreatedSeq:    ev.Seq,
			Revision:      ev.Seq,
			WorkspaceID:   ev.WorkspaceID,
			ThreadID:      ev.ThreadID,
			Role:          "user",
			PracticeAgent: p.PracticeAgent, PracticeWorkspace: p.PracticeWorkspace, AccessID: p.AccessID,
			IsolatedTargets: p.IsolatedTargets,
			ActorID:         ev.ActorID,
			Content:         p.Content,
			Status:          "done",
			CreatedAt:       ev.Timestamp,
		}
		s.Turns[ev.ThreadID] = append(s.Turns[ev.ThreadID], turn)
		s.turnByID[turn.ID] = turn
		if p.AwaitingStart && ev.ThreadID != "" && ev.TurnID != "" {
			if s.awaitingStart == nil {
				s.awaitingStart = make(map[string]string)
			}
			s.awaitingStart[ev.ThreadID] = ev.TurnID
		} else if ev.ThreadID != "" {
			delete(s.awaitingStart, ev.ThreadID)
		}
		if th := s.Threads[ev.ThreadID]; th != nil {
			th.UpdatedAt = ev.Timestamp
		}

	case journal.EventTurnStarted:
		if _, exists := s.turnByID[ev.TurnID]; exists && ev.TurnID != "" {
			return
		}
		delete(s.awaitingStart, ev.ThreadID)
		s.addAssistantTurn(ev)
		if th := s.Threads[ev.ThreadID]; th != nil {
			th.Running = true
			th.UpdatedAt = ev.Timestamp
		}

	case journal.EventTurnTextDelta, journal.EventTurnThoughtDelta:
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

	case journal.EventTurnToolEvent:
		if turn := s.turnByID[ev.TurnID]; turn != nil {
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

	case journal.EventTurnBackground:
		if turn := s.turnByID[ev.TurnID]; turn != nil && turn.Status == "streaming" {
			turn.Background = true
		}

	case journal.EventTurnContextUpdated:
		if turn := s.turnByID[ev.TurnID]; turn != nil && turn.Status == "streaming" {
			var usage struct {
				Size int64 `json:"contextSize"`
				Used int64 `json:"contextUsed"`
			}
			if json.Unmarshal(ev.Payload, &usage) == nil && (usage.Size > 0 || usage.Used > 0) {
				turn.ContextSize, turn.ContextUsed = usage.Size, usage.Used
			}
		}

	case journal.EventTurnPlanUpdated:
		if turn := s.turnByID[ev.TurnID]; turn != nil {
			var steps []PlanStep
			_ = json.Unmarshal(ev.Payload, &steps)
			turn.Plan = steps
		}

	case journal.EventTurnPermissionAsked:
		if thread := s.Threads[ev.ThreadID]; thread != nil && thread.ScheduledJobID != "" {
			s.agenda.Permission(ev.Seq, ev.ThreadID, ev.TurnID, ev.Payload, true)
		}
		if turn := s.turnByID[ev.TurnID]; turn != nil {
			var pv PermissionView
			_ = json.Unmarshal(ev.Payload, &pv)
			pv.Status = "pending"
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

	case journal.EventTurnPermissionDecided:
		if thread := s.Threads[ev.ThreadID]; thread != nil && thread.ScheduledJobID != "" {
			s.agenda.Permission(ev.Seq, ev.ThreadID, ev.TurnID, ev.Payload, false)
		}
		if turn := s.turnByID[ev.TurnID]; turn != nil {
			var p struct {
				Project   *policy.ProjectSelection `json:"project,omitempty"`
				RequestID string                   `json:"requestId"`
				OptionID  string                   `json:"optionId"`
				Title     string                   `json:"title,omitempty"`
				ToolCall  string                   `json:"toolCallId,omitempty"`
				Auto      bool                     `json:"auto,omitempty"`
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
					matched = true
				}
			}
			if !matched && p.Auto && p.RequestID != "" {
				turn.Permissions = append(turn.Permissions, PermissionView{
					RequestID:  p.RequestID,
					ToolCallID: p.ToolCall,
					Title:      p.Title,
					Status:     status,
					Decision:   p.OptionID,
				})
				recordTurnPermissionBlock(turn, p.RequestID)
			}
		}

	case journal.EventTurnCompleted, journal.EventTurnInterrupted:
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
			turn.InputTokens = p.InputTokens
			turn.OutputTokens = p.OutputTokens
			turn.CostSource = p.CostSource
			turn.CachedReadTokens = p.CachedReadTokens
			turn.TokensReported = p.TokensReported || p.InputTokens > 0 || p.OutputTokens > 0
			if p.ContextSize > 0 || p.ContextUsed > 0 {
				turn.ContextSize, turn.ContextUsed = p.ContextSize, p.ContextUsed
			}
			turn.CostUSD = p.CostUSD
			if p.CostSource != CostReported && p.CostSource != CostEstimated {
				turn.CostSource = CostUnavailable
				turn.CostUSD = 0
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

	case journal.EventTurnQueued:
		if th := s.Threads[ev.ThreadID]; th != nil {
			var q QueueItem
			_ = json.Unmarshal(ev.Payload, &q)
			q.IsolatedTargets = th.restoreTargets(q.IsolatedTargets, q.Content)
			th.Queue = append(th.Queue, q)
		}

	case journal.EventTurnQueuePopped:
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

	case journal.EventTurnQueueRevised:
		var revised struct {
			Items []QueueItem `json:"items"`
		}
		if th := s.Threads[ev.ThreadID]; th != nil && json.Unmarshal(ev.Payload, &revised) == nil && len(revised.Items) > 0 {
			th.restoreQueueTargets(revised.Items)
			th.Queue = revised.Items
		}
	case journal.EventTurnQueuePrioritized:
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

	case journal.EventTurnQueueCleared:
		if th := s.Threads[ev.ThreadID]; th != nil {
			th.Queue = []QueueItem{}
		}

	case journal.EventTurnPatch:
		if turn := s.turnByID[ev.TurnID]; turn != nil && turn.ThreadID == ev.ThreadID && turn.WorkspaceID == ev.WorkspaceID {
			var view projectbroker.View
			if json.Unmarshal(ev.Payload, &view) == nil && view.ID != "" {
				turn.Patch = &view
			}
		}
	case journal.EventSnapshotCreated:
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

	case journal.EventArtifactUpserted:
		var a ArtifactView
		_ = json.Unmarshal(ev.Payload, &a)
		a.UpdatedAt = ev.Timestamp
		s.Artifacts[a.ID] = &a

	case journal.EventAnchorCreated:
		var a AnchorView
		_ = json.Unmarshal(ev.Payload, &a)
		if a.Messages == nil {
			a.Messages = []SideMessage{}
		}
		a.UpdatedAt = ev.Timestamp
		s.Anchors[a.ID] = &a

	case journal.EventAnchorUpdated:
		var p struct {
			ID         string `json:"id"`
			Status     string `json:"status"`
			Note       string `json:"note"`
			Intent     string `json:"intent"`
			SnapshotID string `json:"snapshotId"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if a := s.Anchors[p.ID]; a != nil {
			if p.Status != "" {
				a.Status = p.Status
			}
			if p.Note != "" {
				a.Note = p.Note
			}
			if p.Intent != "" {
				a.Intent = p.Intent
			}
			if p.SnapshotID != "" {
				a.SnapshotID = p.SnapshotID
			}
			a.UpdatedAt = ev.Timestamp
		}

	case journal.EventAnchorReplied:
		var p struct {
			AnchorID string `json:"anchorId"`
			Role     string `json:"role"`
			ActorID  string `json:"actorId"`
			Content  string `json:"content"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if a := s.Anchors[p.AnchorID]; a != nil {
			a.Messages = append(a.Messages, SideMessage{
				Role:      p.Role,
				ActorID:   p.ActorID,
				Content:   p.Content,
				CreatedAt: ev.Timestamp,
			})
			a.UpdatedAt = ev.Timestamp
		}

	case journal.EventAnchorDeleted:
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		delete(s.Anchors, p.ID)

	case journal.EventScratchCreated:
		var sc ScratchView
		_ = json.Unmarshal(ev.Payload, &sc)
		if sc.Status == "" {
			sc.Status = "open"
		}
		sc.CreatedAt = ev.Timestamp
		sc.UpdatedAt = ev.Timestamp
		if s.Scratches == nil {
			s.Scratches = make(map[string]*ScratchView)
		}
		s.Scratches[sc.ID] = &sc

	case journal.EventScratchUpdated:
		var p struct {
			ID          string   `json:"id"`
			WorkspaceID *string  `json:"workspaceId"`
			Title       *string  `json:"title"`
			Content     *string  `json:"content"`
			Status      string   `json:"status"`
			Tags        []string `json:"tags"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if sc := s.Scratches[p.ID]; sc != nil {
			if p.WorkspaceID != nil {
				sc.WorkspaceID = *p.WorkspaceID
			}
			if p.Title != nil {
				sc.Title = *p.Title
			}
			if p.Content != nil {
				sc.Content = *p.Content
			}
			if p.Status != "" {
				sc.Status = p.Status
			}
			if p.Tags != nil {
				sc.Tags = append([]string(nil), p.Tags...)
			}
			sc.UpdatedAt = ev.Timestamp
		}

	case journal.EventScratchDeleted:
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		delete(s.Scratches, p.ID)

	case journal.EventLearnTopicUpserted:
		var t LearnTopicView
		_ = json.Unmarshal(ev.Payload, &t)
		t.UpdatedAt = ev.Timestamp
		if existing, ok := s.LearnTopics[t.ID]; ok && len(t.RetellHistory) == 0 {
			t.RetellHistory = existing.RetellHistory
		}
		s.LearnTopics[t.ID] = &t

	case journal.EventLearnRetellLogged:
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

	case journal.EventUsageRecorded:
		var u UsageEntry
		_ = json.Unmarshal(ev.Payload, &u)
		u.Timestamp = ev.Timestamp
		if u.CostSource != CostReported && u.CostSource != CostEstimated {
			u.CostSource = CostUnavailable
		}
		// Older records have no source or token-validity marker. Keep positive
		// token values unless an explicit legacy correction removed them.
		if !u.TokensReported && (u.InputTokens > 0 || u.OutputTokens > 0) {
			u.TokensReported = true
		}
		if u.CostSource == CostUnavailable {
			u.CostUSD = 0
			s.UsageUnpriced++
		}
		if !u.TokensReported {
			u.InputTokens, u.CachedReadTokens, u.OutputTokens = 0, 0, 0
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
			cutoff := time.Now().UTC().Add(-24 * time.Hour)
			kept := s.RecentUsage[:0]
			for _, item := range s.RecentUsage {
				if !item.Timestamp.Before(cutoff) {
					kept = append(kept, item)
				}
			}
			s.RecentUsage = kept
		}
	}
}

// deriveAskCardsFromTools extracts canonical askquestion items from a turn's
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
		IsolatedUserTurn string `json:"isolatedUserTurn"`
		ActorName        string `json:"actorName"`
		Model            string `json:"model"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	turn := &TurnView{
		IsolatedUserTurn: p.IsolatedUserTurn,
		ID:               ev.TurnID,
		CreatedSeq:       ev.Seq,
		Revision:         ev.Seq,
		WorkspaceID:      ev.WorkspaceID,
		ThreadID:         ev.ThreadID,
		Role:             "assistant",
		ActorID:          ev.ActorID,
		ActorName:        p.ActorName,
		Model:            p.Model,
		Status:           "streaming",
		CreatedAt:        ev.Timestamp,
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
