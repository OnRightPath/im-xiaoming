package actor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/grouprouting"
	"im-xiaoming/internal/store"
)

const (
	workspaceGitStatusTimeout = 250 * time.Millisecond
	sharedBrainstormFraming   = "[Shared Family Brainstorming Thread]\nMultiple family members may post messages here; user turns show the speaker's name. Respond directly to the latest request while taking preceding brainstorming context into account."
)

func IsSlashCommand(prompt string) bool { return grouprouting.IsSlashCommand(prompt) }

type turnPrompts struct {
	sessionID string
	current   string
	fresh     string

	buildFresh     func(context.Context) (string, error)
	sentCollabSig  string
	freshCollabSig string
}

func (req *RunRequest) SelectSessionPrompt(ctx context.Context, fresh bool) error {
	build := req.buildFresh
	req.buildFresh = nil
	if !fresh {
		return nil
	}
	text := req.FreshSessionPrompt

	if build != nil {
		var err error
		text, err = build(ctx)
		if err != nil {
			return err
		}
	}
	if strings.TrimSpace(text) != "" {
		req.Prompt = text
	}
	return nil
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
	return r.preparePromptsForOwner(ctx, tc.UserID, tc, tc, th, ag, cwd, true, false, ag.ID, userTurnID, turnID, prompt, callablePeers, relay)
}

func (r *Runtime) preparePromptsForOwner(
	ctx context.Context,
	ownerUserID int64,
	actorTC *tenant.Context,
	execTC *tenant.Context,
	th *projection.ThreadView,
	ag *store.AgentRecord,
	cwd string,
	wsShared bool,
	sharedMode bool,
	sessionKey string,
	userTurnID, turnID, prompt string,
	callablePeers []*store.AgentRecord,
	relay *relayTurnContext,
) (turnPrompts, error) {
	crossTenant := actorTC.UserID != ownerUserID
	var acpSID string
	var explicitAgentSession bool
	if crossTenant {
		if th.ACPSessions != nil {
			acpSID = th.ACPSessions[sessionKey]
		}
		explicitAgentSession = acpSID != ""
	} else {
		acpSID = th.SessionIDFor(ag.ID)
		explicitAgentSession = th.ACPSessions[ag.ID] != ""
	}

	st, err := r.proj.StateFor(ownerUserID)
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
	if strings.TrimSpace(execTC.ScopedWorkspaceRoot) != "" {
		allowOutsideRoot = execTC.ScopedWorkspaceRoot
	} else if !execTC.IsAdmin() {
		allowOutsideRoot = execTC.WorkspaceRoot
	}
	var wsIndex workspacePathIndex
	if crossTenant {
		if wsShared {
			wsIndex = workspacePathIndex{currentWSID: th.WorkspaceID, currentCWD: cwd}
		}
	} else {
		wsIndex = r.buildWorkspacePathIndex(ownerUserID, th, cwd)
	}
	dedicatedWB := isDedicatedWhiteboardPrompt(prompt)

	workspaceAnchor := ""
	collabGuide := ""
	collabSig := ""
	provider, _ := r.transport.(interface{ NativeAvailable() bool })
	if !dedicatedWB && (provider == nil || !provider.NativeAvailable()) {
		if !crossTenant || wsShared {
			wsInfo := r.buildWorkspaceContextInfoForOwner(ctx, ownerUserID, execTC, th, cwd, crossTenant)
			facts := extractThreadFactsInContext(tl.allPrior, wsIndex, allowOutsideRoot, !crossTenant)
			workspaceAnchor = formatWorkspaceAnchor(wsInfo, facts)
		}
		if !sharedMode {
			collabGuide = formatAgentCollaborationGuide(ag.ID, callablePeers)
			if collabGuide != "" {
				collabSig = peerRosterSignature(ag.ID, callablePeers)
			}
		}
	}

	rec := turnRecipient{
		groupThread:   th != nil && th.Kind == "group",
		recipientID:   ag.ID,
		recipientName: ag.Name,
	}

	speakerName := ""
	sharedNote := ""
	if sharedMode {
		speakerName = share.ContextDisplayName(actorTC)
		sharedNote = sharedBrainstormFraming
		if crossTenant && !wsShared {
			sharedNote += "\nOnly this conversation is shared. The workspace is empty and read-only. Do not assume access to the owner's files or attempt to edit them."
		}
	}
	userHeader := "[User]"
	if speakerName != "" {
		userHeader = "[User (" + speakerName + ")]"
	}

	history := promptHistory{page: page, crossTenant: crossTenant, ws: wsIndex, root: allowOutsideRoot, recipient: rec}
	peerSection, err := history.format(ctx, tl.peerReplies, peerRepliesMaxRunes)
	if err != nil {
		return turnPrompts{}, err
	}
	handoffBlock := formatRelayHandoffBlock(relay)

	systemPrompt := ag.SystemPrompt
	buildFresh := func(ctx context.Context) (string, error) {
		hist, err := history.format(ctx, tl.beforeUser, freshHistoryMaxRunes)
		if err != nil {
			return "", err
		}
		text := assembleSessionPromptWithSpeaker(systemPrompt, collabGuide, workspaceAnchor, hist, prompt, speakerName, sharedNote)
		if peerSection != "" {
			text += "\n\n[Peer Replies to This Request So Far]\n" + peerSection
		}
		if handoffBlock != "" {
			text += "\n\n" + handoffBlock
		}
		return text, nil
	}
	if acpSID == "" {
		text, err := buildFresh(ctx)
		if err != nil {
			return turnPrompts{}, err
		}
		return turnPrompts{current: text, fresh: text, sentCollabSig: collabSig}, nil
	}

	sentCollabSig := ""
	finalPrompt := prompt
	var resumePrefix []string
	if strings.TrimSpace(ag.SystemPrompt) != "" {
		resumePrefix = append(resumePrefix, "[System Instructions]\n"+ag.SystemPrompt)
	}
	if sharedNote != "" {
		resumePrefix = append(resumePrefix, sharedNote)
	}
	if collabGuide != "" && r.sentCollabGuideSignature(ownerUserID, th.ID, sessionKey) != collabSig {
		resumePrefix = append(resumePrefix, collabGuide)
		sentCollabSig = collabSig
	}

	lastOwnIdx := lastCompletedActorTurnIdxForSender(tl.allPrior, ag.ID, sharedMode, actorTC.UserID, ownerUserID)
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
		delta, err := history.deltaForSender(ctx, tl, ag.ID, sharedMode, actorTC.UserID, ownerUserID)
		if err != nil {
			return turnPrompts{}, err
		}
		if delta != "" {
			resumePrefix = append(resumePrefix, delta)
		}
		if len(resumePrefix) > 0 {
			finalPrompt = strings.Join(resumePrefix, "\n\n") + "\n\n" + userHeader + "\n" + prompt
		} else if peerSection != "" || handoffBlock != "" || speakerName != "" {
			finalPrompt = userHeader + "\n" + prompt
		}
		if peerSection != "" {
			finalPrompt += "\n\n[Peer Replies to This Request So Far]\n" + peerSection
		}
		if handoffBlock != "" {
			finalPrompt += "\n\n" + handoffBlock
		}
	}

	return turnPrompts{
		sessionID:  acpSID,
		current:    finalPrompt,
		buildFresh: buildFresh,

		sentCollabSig:  sentCollabSig,
		freshCollabSig: collabSig,
	}, nil
}

func lastCompletedActorTurnIdx(turns []*projection.TurnView, actorID string) int {
	return lastCompletedActorTurnIdxForSender(turns, actorID, false, 0, 0)
}

func lastCompletedActorTurnIdxForSender(turns []*projection.TurnView, actorID string, matchSender bool, senderUserID, ownerUserID int64) int {
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if t == nil || t.Role == "user" || t.ActorID != actorID || t.Status != "done" {
			continue
		}
		if matchSender && senderUserID != 0 {
			trig := t.TriggeredByUserID
			if trig == 0 {
				trig = ownerUserID
			}
			if trig != senderUserID {
				continue
			}
		}
		return i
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
	return r.buildWorkspaceContextInfoForOwner(ctx, tc.UserID, tc, th, cwd, false)
}

func (r *Runtime) buildWorkspaceContextInfoForOwner(ctx context.Context, ownerUserID int64, execTC *tenant.Context, th *projection.ThreadView, cwd string, crossTenant bool) workspaceContextInfo {
	displayCWD := cwd
	displayRoot := execTC.WorkspaceRoot
	if crossTenant {
		displayCWD = ""
		displayRoot = ""
	}
	info := workspaceContextInfo{
		CWD:           displayCWD,
		WorkspaceRoot: displayRoot,
		IsAdmin:       execTC.DirectAdmin(),
	}
	if th != nil && th.WorkspaceID != "" {
		if st, err := r.proj.StateFor(ownerUserID); err == nil {
			if ws, ok := st.GetWorkspace(th.WorkspaceID); ok {
				info.WorkspaceName = ws.Name
			}
		}
	}
	if r.workspace != nil && cwd != "" {
		gitCtx, cancel := context.WithTimeout(ctx, workspaceGitStatusTimeout)
		defer cancel()
		if st, err := r.workspace.GitStatus(gitCtx, execTC, cwd); err == nil && st != nil && st.IsRepo {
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
	return h.deltaForSender(ctx, tl, actorID, false, 0, 0)
}

func (h promptHistory) deltaForSender(ctx context.Context, tl promptTimeline, actorID string, matchSender bool, senderUserID, ownerUserID int64) (string, error) {
	if len(tl.allPrior) == 0 {
		return "", nil
	}
	lastIdx := lastCompletedActorTurnIdxForSender(tl.beforeUser, actorID, matchSender, senderUserID, ownerUserID)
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
