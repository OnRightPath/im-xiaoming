package projection

import (
	"encoding/json"
	"slices"
	"strings"

	"im-xiaoming/internal/kernel/journal"
)

func (s *TenantState) applyThreadCreatedOrForkedLocked(ev journal.Event) {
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
	p.CreatedSeq = ev.Seq
	if p.TitleSource == "" {
		if ev.Kind == journal.EventThreadForked || !IsPlaceholderTitle(p.Title) {
			p.TitleSource = TitleSourceManual
		} else {
			p.TitleSource = TitleSourcePlaceholder
		}
	}
	p.restoreQueueTargets(p.Queue)
	s.Threads[p.ID] = p
	if ev.Kind == journal.EventThreadForked {
		s.inheritTurns(created, ev.Seq)
	}
}

func (s *TenantState) applyThreadUpdatedLocked(ev journal.Event) {
	t := s.Threads[ev.ThreadID]
	if t == nil {
		return
	}
	previous := t.Directory
	defer reconcileThreadSavedTrees(t, previous)

	var patch map[string]any
	_ = json.Unmarshal(ev.Payload, &patch)

	s.applyThreadDirectoryPatchLocked(t, ev, patch)
	applyThreadWriteStatePatch(t, patch)
	applyThreadWorkspacePatch(t, patch)
	if v, ok := patch["title"].(string); ok {
		t.Title = v
		if src, hasSrc := patch["titleSource"].(string); hasSrc && src != "" {
			t.TitleSource = src
		} else if ev.ActorID == "auto-title" {
			t.TitleSource = TitleSourceAuto
		} else if IsPlaceholderTitle(v) {
			t.TitleSource = TitleSourcePlaceholder
		} else {
			t.TitleSource = TitleSourceManual
		}
	}
	applyThreadAgentPatch(t, patch)
	applyThreadSessionPatch(t, patch)
	applyThreadSettingsPatch(t, patch)
	applyThreadGroupPatch(t, patch)

	if preserve, _ := patch["preserveUpdatedAt"].(bool); !preserve {
		t.UpdatedAt = ev.Timestamp
	}
}

func reconcileThreadSavedTrees(t *ThreadView, previous *DirectoryGrant) {
	if previous != nil && previous.Tree != "" && (t.Directory == nil || previous.Tree != t.Directory.Tree) {
		t.SavedTrees = append(t.SavedTrees, *previous)
	}
	if t.Directory != nil && t.Directory.Tree != "" {
		t.SavedTrees = slices.DeleteFunc(t.SavedTrees, func(saved DirectoryGrant) bool { return saved.Tree == t.Directory.Tree })
	}
}

func (s *TenantState) applyThreadDirectoryPatchLocked(t *ThreadView, ev journal.Event, patch map[string]any) {
	if _, ok := patch["directory"]; !ok {
		return
	}
	var access struct {
		Directory *DirectoryGrant `json:"directory"`
	}
	if json.Unmarshal(ev.Payload, &access) != nil {
		return
	}
	t.Directory = access.Directory
	if access.Directory == nil {
		return
	}
	if assistant := s.turnByID[ev.TurnID]; assistant != nil && assistant.ThreadID == ev.ThreadID {
		if user := s.turnByID[assistant.IsolatedUserTurn]; user != nil && user.ThreadID == ev.ThreadID {
			user.AccessID = access.Directory.ID
		}
	}
}

func applyThreadWriteStatePatch(t *ThreadView, patch map[string]any) {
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
}

func applyThreadWorkspacePatch(t *ThreadView, patch map[string]any) {
	v, ok := patch["workspaceId"].(string)
	if !ok || strings.TrimSpace(v) == "" {
		return
	}
	nextWS := strings.TrimSpace(v)
	if t.WorkspaceID != "" && nextWS != t.WorkspaceID {
		t.Directory = nil
		// Switching workspace invalidates all bound ACP sessions (CWD & mounts changed).
		t.ACPSessionID = ""
		t.ACPSessions = map[string]string{}
	}
	t.WorkspaceID = nextWS
}

func applyThreadAgentPatch(t *ThreadView, patch map[string]any) {
	v, ok := patch["agentId"].(string)
	if !ok {
		return
	}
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
		return
	}
	t.AgentID = v
}

func applyThreadSessionPatch(t *ThreadView, patch map[string]any) {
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
			return
		}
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

func applyThreadSettingsPatch(t *ThreadView, patch map[string]any) {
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
}

func applyThreadGroupPatch(t *ThreadView, patch map[string]any) {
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
}

func (s *TenantState) applyThreadDeletedLocked(ev journal.Event) {
	s.lastRemoval = ev.Seq
	if turns := s.Turns[ev.ThreadID]; len(turns) > 0 {
		for _, t := range turns {
			delete(s.turnByID, t.ID)
		}
	}
	delete(s.awaitingStart, ev.ThreadID)
	delete(s.Threads, ev.ThreadID)
	delete(s.Turns, ev.ThreadID)
}
