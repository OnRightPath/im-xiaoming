package actor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/grouprouting"
	"im-xiaoming/internal/store"
)

const workspaceGitStatusTimeout = 250 * time.Millisecond

func IsSlashCommand(prompt string) bool { return grouprouting.IsSlashCommand(prompt) }

type turnPrompts struct {
	sessionID      string
	current        string
	fresh          string
	sentGuide      bool
	freshGuide     bool
	sentCollabSig  string
	freshCollabSig string
}

type promptTimeline struct {
	allPrior    []*projection.TurnView
	beforeUser  []*projection.TurnView
	peerReplies []*projection.TurnView
	userIdx     int
}

// IsStandardChat excludes auxiliary turns and prompts with a dedicated format.
func (req RunRequest) IsStandardChat() bool {
	return req.Profile == ProfileChat && !IsSlashCommand(req.Prompt) && !isDedicatedWhiteboardPrompt(req.Prompt)
}

func (r *Runtime) preparePrompts(ctx context.Context, tc *tenant.Context, th *projection.ThreadView, ag *store.AgentRecord, cwd, userTurnID, turnID, prompt string, callablePeers []*store.AgentRecord, relay *relayTurnContext) turnPrompts {
	acpSID := ""
	explicitAgentSession := false
	if th.ACPSessions != nil {
		if sid := th.ACPSessions[ag.ID]; sid != "" {
			acpSID = sid
			explicitAgentSession = true
		}
	}
	if acpSID == "" && th.Kind != "group" && ag.ID == th.AgentID && th.ACPSessionID != "" {
		acpSID = th.ACPSessionID
	}

	tl := r.timelineForCurrentTurn(tc.UserID, th.ID, userTurnID, turnID, prompt)

	if acpSID != "" && !explicitAgentSession {
		// Defense-in-depth for pre-existing legacy threads where an agent switch occurred without
		// per-agent ACPSessions: if another agent produced the last assistant turn before this
		// user turn, force a fresh session so the new agent inherits full conversation context.
		if lastActor := lastAssistantActorIDFromTurns(tl.beforeUser, len(tl.beforeUser), turnID); lastActor != "" && lastActor != ag.ID {
			acpSID = ""
		}
	}

	if IsSlashCommand(prompt) {
		return turnPrompts{sessionID: acpSID, current: prompt, fresh: prompt}
	}

	allowOutsideRoot := ""
	if !tc.IsAdmin() {
		allowOutsideRoot = tc.WorkspaceRoot
	}
	wsIndex := r.buildWorkspacePathIndex(tc.UserID, th, cwd)
	dedicatedWB := isDedicatedWhiteboardPrompt(prompt)

	workspaceAnchor := ""
	collabGuide := ""
	collabSig := ""
	if !dedicatedWB {
		wsInfo := r.buildWorkspaceContextInfo(ctx, tc, th, cwd)
		facts := extractThreadFactsInContext(tl.allPrior, wsIndex, allowOutsideRoot, true)
		workspaceAnchor = formatWorkspaceAnchor(wsInfo, facts)
		collabGuide = formatAgentCollaborationGuide(ag.ID, callablePeers)
		if collabGuide != "" {
			collabSig = peerRosterSignature(ag.ID, callablePeers)
		}
	}

	rec := turnRecipient{
		groupThread:   th != nil && th.Kind == "group",
		recipientID:   ag.ID,
		recipientName: ag.Name,
	}

	peerSection := ""
	if len(tl.peerReplies) > 0 {
		peerSection = formatTurnsBudgetedForRecipientInContext(tl.peerReplies, 0, len(tl.peerReplies), wsIndex, allowOutsideRoot, peerRepliesMaxRunes, rec)
	}
	handoffBlock := formatRelayHandoffBlock(relay)

	// Always build the canonical fresh-session prompt (workspace anchor + peer roster +
	// budgeted history + whiteboard guide). Passing FreshSessionPrompt alongside Prompt
	// guarantees that even if an existing ACP session cannot be resumed (e.g., idle eviction,
	// server restart, or LoadSession fallback), the newly spawned session receives the full
	// deterministic handoff cleanly.
	hist := formatTurnsBudgetedForRecipientInContext(tl.beforeUser, 0, len(tl.beforeUser), wsIndex, allowOutsideRoot, freshHistoryMaxRunes, rec)
	freshPrompt := buildFreshSessionPromptFull(ag.SystemPrompt, collabGuide, workspaceAnchor, hist, prompt)
	if peerSection != "" {
		freshPrompt += "\n\n[Peer Replies to This Request So Far]\n" + peerSection
	}
	if handoffBlock != "" {
		freshPrompt += "\n\n" + handoffBlock
	}
	freshGuide := !dedicatedWB && shouldInjectFullInlineWhiteboardGuide(prompt, hist)
	sentFullInlineGuide := false
	sentCollabSig := ""

	finalPrompt := prompt
	if acpSID == "" {
		finalPrompt = freshPrompt
		sentFullInlineGuide = freshGuide
		sentCollabSig = collabSig
	} else {
		var resumePrefix []string
		if strings.TrimSpace(ag.SystemPrompt) != "" {
			resumePrefix = append(resumePrefix, "[System Instructions]\n"+ag.SystemPrompt)
		}
		if shouldUpgradeResumeWithFullWhiteboardGuide(prompt) && !r.hasSentFullWhiteboardGuide(tc.UserID, th.ID, ag.ID) {
			resumePrefix = append(resumePrefix, inlineWhiteboardGuide)
			sentFullInlineGuide = true
		}
		if collabGuide != "" && r.sentCollabGuideSignature(tc.UserID, th.ID, ag.ID) != collabSig {
			resumePrefix = append(resumePrefix, collabGuide)
			sentCollabSig = collabSig
		}

		lastOwnIdx := lastCompletedActorTurnIdx(tl.allPrior, ag.ID)
		repliedInCurrentRound := tl.userIdx >= 0 && lastOwnIdx > tl.userIdx
		if repliedInCurrentRound {
			// Hop 2+ bounce-back in the same user round: this agent's active ACP session
			// already holds the user prompt and its own earlier reply, so deliver only the
			// subsequent peer replies, modified-file warning, and handoff directive.
			afterOwnStart := lastOwnIdx + 1
			if filesBlock := formatDeltaModifiedFilesBlock(tl.allPrior, afterOwnStart, len(tl.allPrior), wsIndex, allowOutsideRoot); filesBlock != "" {
				resumePrefix = append(resumePrefix, filesBlock)
			}
			if afterOwnText := formatTurnsBudgetedForRecipientInContext(tl.allPrior, afterOwnStart, len(tl.allPrior), wsIndex, allowOutsideRoot, peerRepliesMaxRunes, rec); afterOwnText != "" {
				resumePrefix = append(resumePrefix, "[Peer Replies Since Your Last Reply]\n"+afterOwnText)
			}
			if handoffBlock != "" {
				resumePrefix = append(resumePrefix, handoffBlock)
			}
			if len(resumePrefix) > 0 {
				finalPrompt = strings.Join(resumePrefix, "\n\n")
			}
		} else {
			if delta := buildDeltaHandoffForActorInContext(tl, ag.ID, wsIndex, allowOutsideRoot, rec); delta != "" {
				resumePrefix = append(resumePrefix, delta)
			}
			if len(resumePrefix) > 0 {
				finalPrompt = strings.Join(resumePrefix, "\n\n") + "\n\n[User]\n" + prompt
			} else if peerSection != "" || handoffBlock != "" {
				finalPrompt = "[User]\n" + prompt
			}
			if peerSection != "" {
				finalPrompt += "\n\n[Peer Replies to This Request So Far]\n" + peerSection
			}
			if handoffBlock != "" {
				finalPrompt += "\n\n" + handoffBlock
			}
		}
	}

	return turnPrompts{
		sessionID:      acpSID,
		current:        finalPrompt,
		fresh:          freshPrompt,
		sentGuide:      sentFullInlineGuide,
		freshGuide:     freshGuide,
		sentCollabSig:  sentCollabSig,
		freshCollabSig: collabSig,
	}
}

func lastCompletedActorTurnIdx(turns []*projection.TurnView, actorID string) int {
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if t != nil && t.Role != "user" && t.ActorID == actorID && t.Status == "done" {
			return i
		}
	}
	return -1
}

func (r *Runtime) buildWorkspacePathIndex(userID int64, th *projection.ThreadView, cwd string) workspacePathIndex {
	idx := workspacePathIndex{currentCWD: cwd}
	if th != nil {
		idx.currentWSID = th.WorkspaceID
	}
	if st, err := r.proj.StateFor(userID); err == nil {
		idx.byID = st.WorkspacePaths()
	}
	return idx
}

func (r *Runtime) buildWorkspaceContextInfo(ctx context.Context, tc *tenant.Context, th *projection.ThreadView, cwd string) workspaceContextInfo {
	info := workspaceContextInfo{
		CWD:           cwd,
		WorkspaceRoot: tc.WorkspaceRoot,
		IsAdmin:       tc.IsAdmin(),
	}
	if th != nil && th.WorkspaceID != "" {
		if st, err := r.proj.StateFor(tc.UserID); err == nil {
			if ws, ok := st.GetWorkspace(th.WorkspaceID); ok {
				info.WorkspaceName = ws.Name
			}
		}
	}
	if r.workspace != nil && cwd != "" {
		gitCtx, cancel := context.WithTimeout(ctx, workspaceGitStatusTimeout)
		defer cancel()
		if st, err := r.workspace.GitStatus(gitCtx, tc, cwd); err == nil && st != nil && st.IsRepo {
			info.Git = st
		}
	}
	return info
}

func lastAssistantActorIDFromTurns(turns []*projection.TurnView, end int, excludeTurnID string) string {
	if end > len(turns) {
		end = len(turns)
	}
	for i := end - 1; i >= 0; i-- {
		t := turns[i]
		if t.ID == excludeTurnID || t.Role == "user" || t.Status == "streaming" {
			continue
		}
		if t.ActorID != "" {
			return t.ActorID
		}
	}
	return ""
}

// buildDeltaHandoffForActor builds the incremental handoff block for a resumed agent session
// whenever turns occurred after that agent's last completed reply (both hot-swapped direct
// threads and multi-agent collaborations). Returns "" for uninterrupted continuation.
// Modified files are scanned across tl.allPrior (including peer replies in this round) so a
// resuming agent is always warned before editing files modified by an earlier peer.
func buildDeltaHandoffForActor(tl promptTimeline, actorID, cwd, allowOutsideRoot string) string {
	return buildDeltaHandoffForActorInContext(tl, actorID, workspacePathIndex{currentCWD: cwd}, allowOutsideRoot, turnRecipient{})
}

func formatDeltaModifiedFilesBlock(turns []*projection.TurnView, startIdx, endIdx int, wsIndex workspacePathIndex, allowOutsideRoot string) string {
	changedFiles, extRoots := extractModifiedFilesSince(turns, startIdx, endIdx, wsIndex, allowOutsideRoot)
	if len(changedFiles) == 0 {
		return ""
	}
	modShown, modOmitted := capWithOmitted(changedFiles, maxDeltaModifiedFiles)
	var fileLines []string
	fileLines = append(fileLines, "[Files Modified Since Your Last Reply — Re-read before editing]")
	for _, p := range modShown {
		fileLines = append(fileLines, "- "+displayContextPath(p, wsIndex.currentCWD))
	}
	if modOmitted > 0 {
		fileLines = append(fileLines, fmt.Sprintf("- ... (+%d earlier modified files omitted — check git status / re-read before editing)", modOmitted))
	}
	if len(extRoots) > 0 {
		extShown, extOmitted := capWithOmitted(extRoots, maxAnchorExternalRoots)
		suffix := ""
		if extOmitted > 0 {
			suffix = fmt.Sprintf(" (+%d more)", extOmitted)
		}
		fileLines = append(fileLines, "- Active external directory: "+strings.Join(wrapCode(extShown), ", ")+suffix)
	}
	return strings.Join(fileLines, "\n")
}

func buildDeltaHandoffForActorInContext(tl promptTimeline, actorID string, wsIndex workspacePathIndex, allowOutsideRoot string, rec turnRecipient) string {
	if len(tl.allPrior) == 0 {
		return ""
	}
	lastIdx := lastCompletedActorTurnIdx(tl.beforeUser, actorID)
	deltaStart := 0
	if lastIdx >= 0 {
		deltaStart = lastIdx + 1
	}

	deltaText := ""
	if deltaStart < len(tl.beforeUser) {
		deltaText = formatTurnsBudgetedForRecipientInContext(tl.beforeUser, deltaStart, len(tl.beforeUser), wsIndex, allowOutsideRoot, deltaHistoryMaxRunes, rec)
	}
	filesBlock := formatDeltaModifiedFilesBlock(tl.allPrior, deltaStart, len(tl.allPrior), wsIndex, allowOutsideRoot)
	if deltaText == "" && filesBlock == "" {
		return ""
	}

	var parts []string
	if filesBlock != "" {
		parts = append(parts, filesBlock)
	}
	if deltaText != "" {
		parts = append(parts, "[Conversation Updates Since Your Last Reply]\n"+deltaText)
	}
	return strings.Join(parts, "\n\n")
}

func (r *Runtime) timelineForCurrentTurn(userID int64, threadID, userTurnID, excludeTurnID, currentPrompt string) promptTimeline {
	st, err := r.proj.StateFor(userID)
	if err != nil {
		return promptTimeline{}
	}
	turns, _ := st.ThreadTimeline(threadID)
	return splitTimelineAroundCurrentTurn(nativeHistory(turns), userTurnID, excludeTurnID, currentPrompt)
}

func splitTimelineAroundCurrentTurn(turns []*projection.TurnView, userTurnID, excludeTurnID, currentPrompt string) promptTimeline {
	if len(turns) == 0 {
		return promptTimeline{}
	}
	// Exclude currently streaming turns at the tail (including excludeTurnID).
	end := len(turns)
	for end > 0 && (turns[end-1].Status == "streaming" || (excludeTurnID != "" && turns[end-1].ID == excludeTurnID)) {
		end--
	}
	allPrior := turns[:end]
	if len(allPrior) == 0 {
		return promptTimeline{}
	}

	userIdx := -1
	if userTurnID != "" {
		for i := len(allPrior) - 1; i >= 0; i-- {
			if allPrior[i].ID == userTurnID {
				userIdx = i
				break
			}
		}
	} else if last := allPrior[len(allPrior)-1]; last.Role == "user" && strings.TrimSpace(last.Content) == strings.TrimSpace(currentPrompt) {
		userIdx = len(allPrior) - 1
	}

	if userIdx < 0 {
		return promptTimeline{
			allPrior:   allPrior,
			beforeUser: allPrior,
			userIdx:    -1,
		}
	}

	beforeUser := allPrior[:userIdx]
	var peerReplies []*projection.TurnView
	for i := userIdx + 1; i < len(allPrior); i++ {
		t := allPrior[i]
		if t == nil || t.Role == "user" || t.Status == "streaming" || (excludeTurnID != "" && t.ID == excludeTurnID) {
			continue
		}
		peerReplies = append(peerReplies, t)
	}
	return promptTimeline{
		allPrior:    allPrior,
		beforeUser:  beforeUser,
		peerReplies: peerReplies,
		userIdx:     userIdx,
	}
}

func truncateContextBody(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	n := 0
	for idx := range s {
		if n == maxRunes {
			return s[:idx] + "\n…(truncated)"
		}
		n++
	}
	return s
}
