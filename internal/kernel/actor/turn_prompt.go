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
	buildFresh     func(context.Context) (string, bool, error)
	sentCollabSig  string
	freshCollabSig string
}

func (req *RunRequest) SelectSessionPrompt(ctx context.Context, fresh bool) (bool, error) {
	build := req.buildFresh
	req.buildFresh = nil
	if !fresh {
		return false, nil
	}
	text := req.FreshSessionPrompt
	var guide bool
	if build != nil {
		var err error
		text, guide, err = build(ctx)
		if err != nil {
			return false, err
		}
	}
	if strings.TrimSpace(text) != "" {
		req.Prompt = text
	}
	return guide, nil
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

func (r *Runtime) preparePrompts(ctx context.Context, tc *tenant.Context, th *projection.ThreadView, ag *store.AgentRecord, cwd, userTurnID, turnID, prompt string, callablePeers []*store.AgentRecord, relay *relayTurnContext) (turnPrompts, error) {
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

	st, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return turnPrompts{}, err
	}
	page := st.ThreadSnapshot(th.ID)
	tl := splitTimelineAroundCurrentTurn(nativeHistory(page.Turns), userTurnID, turnID, prompt)

	if acpSID != "" && !explicitAgentSession {
		// Defense-in-depth for pre-existing legacy threads where an agent switch occurred without
		// per-agent ACPSessions: if another agent produced the last assistant turn before this
		// user turn, force a fresh session so the new agent inherits full conversation context.
		if lastActor := lastAssistantActorIDFromTurns(tl.beforeUser, len(tl.beforeUser), turnID); lastActor != "" && lastActor != ag.ID {
			acpSID = ""
		}
	}

	if IsSlashCommand(prompt) {
		return turnPrompts{sessionID: acpSID, current: prompt, fresh: prompt}, nil
	}

	allowOutsideRoot := ""
	if !tc.IsAdmin() {
		allowOutsideRoot = tc.WorkspaceRoot
	}
	wsIndex := r.buildWorkspacePathIndex(tc.UserID, th, cwd)
	dedicatedWB := isDedicatedWhiteboardPrompt(prompt)
	practiceText := tl.userIdx >= 0 && tl.allPrior[tl.userIdx].PracticeAgent != "" && !dedicatedWB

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

	history := promptHistory{page: page, ws: wsIndex, root: allowOutsideRoot, recipient: rec}
	peerSection, err := history.format(ctx, tl.peerReplies, peerRepliesMaxRunes)
	if err != nil {
		return turnPrompts{}, err
	}
	handoffBlock := formatRelayHandoffBlock(relay)

	systemPrompt := ag.SystemPrompt
	buildFresh := func(ctx context.Context) (string, bool, error) {
		hist, err := history.format(ctx, tl.beforeUser, freshHistoryMaxRunes)
		if err != nil {
			return "", false, err
		}
		text := assembleSessionPrompt(systemPrompt, collabGuide, workspaceAnchor, hist, prompt, practiceText)
		if peerSection != "" {
			text += "\n\n[Peer Replies to This Request So Far]\n" + peerSection
		}
		if handoffBlock != "" {
			text += "\n\n" + handoffBlock
		}
		return text, !practiceText && !dedicatedWB && shouldInjectFullInlineWhiteboardGuide(prompt, hist), nil
	}
	if acpSID == "" {
		text, guide, err := buildFresh(ctx)
		if err != nil {
			return turnPrompts{}, err
		}
		return turnPrompts{current: text, fresh: text, sentGuide: guide, sentCollabSig: collabSig}, nil
	}

	sentFullInlineGuide := false
	sentCollabSig := ""
	finalPrompt := prompt
	var resumePrefix []string
	if strings.TrimSpace(ag.SystemPrompt) != "" {
		resumePrefix = append(resumePrefix, "[System Instructions]\n"+ag.SystemPrompt)
	}
	if practiceText {
		resumePrefix = append(resumePrefix, practiceTextGuide)
	} else if shouldUpgradeResumeWithFullWhiteboardGuide(prompt) && !r.hasSentFullWhiteboardGuide(tc.UserID, th.ID, ag.ID) {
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
		afterOwnText, err := history.format(ctx, tl.allPrior[afterOwnStart:], peerRepliesMaxRunes)
		if err != nil {
			return turnPrompts{}, err
		}
		if afterOwnText != "" {
			resumePrefix = append(resumePrefix, "[Peer Replies Since Your Last Reply]\n"+afterOwnText)
		}
		if handoffBlock != "" {
			resumePrefix = append(resumePrefix, handoffBlock)
		}
		if len(resumePrefix) > 0 {
			finalPrompt = strings.Join(resumePrefix, "\n\n")
		}
	} else {
		delta, err := history.delta(ctx, tl, ag.ID)
		if err != nil {
			return turnPrompts{}, err
		}
		if delta != "" {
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

	return turnPrompts{
		sessionID:      acpSID,
		current:        finalPrompt,
		buildFresh:     buildFresh,
		sentGuide:      sentFullInlineGuide,
		sentCollabSig:  sentCollabSig,
		freshCollabSig: collabSig,
	}, nil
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
	history := promptHistory{ws: workspacePathIndex{currentCWD: cwd}, root: allowOutsideRoot}
	text, _ := history.delta(context.Background(), tl, actorID)
	return text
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

func (h promptHistory) delta(ctx context.Context, tl promptTimeline, actorID string) (string, error) {
	if len(tl.allPrior) == 0 {
		return "", nil
	}
	lastIdx := lastCompletedActorTurnIdx(tl.beforeUser, actorID)
	deltaStart := 0
	if lastIdx >= 0 {
		deltaStart = lastIdx + 1
	}

	deltaText, err := h.format(ctx, tl.beforeUser[deltaStart:], deltaHistoryMaxRunes)
	if err != nil {
		return "", err
	}
	filesBlock := formatDeltaModifiedFilesBlock(tl.allPrior, deltaStart, len(tl.allPrior), h.ws, h.root)
	if deltaText == "" && filesBlock == "" {
		return "", nil
	}

	var parts []string
	if filesBlock != "" {
		parts = append(parts, filesBlock)
	}
	if deltaText != "" {
		parts = append(parts, "[Conversation Updates Since Your Last Reply]\n"+deltaText)
	}
	return strings.Join(parts, "\n\n"), nil
}

func splitTimelineAroundCurrentTurn(turns []*projection.TurnView, userTurnID, excludeTurnID, currentPrompt string) promptTimeline {
	if len(turns) == 0 {
		return promptTimeline{userIdx: -1}
	}
	// Exclude currently streaming turns at the tail (including excludeTurnID).
	end := len(turns)
	for end > 0 && (turns[end-1].Status == "streaming" || (excludeTurnID != "" && turns[end-1].ID == excludeTurnID)) {
		end--
	}
	allPrior := turns[:end]
	if len(allPrior) == 0 {
		return promptTimeline{userIdx: -1}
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
