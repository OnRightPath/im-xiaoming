package actor

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/pkg/grouprouting"
)

const (
	freshHistoryMaxRunes    = 24000
	deltaHistoryMaxRunes    = 12000
	peerRepliesMaxRunes     = 8000
	overflowTurnSoftCap     = 5000 // applied only when total history exceeds budget
	headHistoryMaxRunes     = 4500
	indexHistoryMaxRunes    = 3500
	maxTurnActionsRunes     = 360
	maxAnchorModifiedFiles  = 20
	maxDeltaModifiedFiles   = 50
	maxAnchorFailedWrites   = 10
	maxAnchorReadFiles      = 12
	maxAnchorCommands       = 5
	maxAnchorExternalRoots  = 4
)

type workspaceContextInfo struct {
	WorkspaceName string
	CWD           string
	WorkspaceRoot string
	IsAdmin       bool
	Git           *workspace.GitStatus
}

// workspacePathIndex maps historical workspace IDs to their absolute root paths so
// relative paths from turns recorded before a workspace switch resolve against the
// workspace where those actions actually occurred, never against the new workspace.
type workspacePathIndex struct {
	currentWSID string
	currentCWD  string
	byID        map[string]string
}

func (w workspacePathIndex) resolveTurnCWD(turnWSID string) (string, bool) {
	if turnWSID == "" || turnWSID == w.currentWSID || (w.currentWSID == "" && len(w.byID) == 0) {
		return w.currentCWD, true
	}
	if w.byID != nil {
		if p := w.byID[turnWSID]; p != "" {
			return p, true
		}
	}
	return "", false
}

func (w workspacePathIndex) isCurrentWorkspace(turnWSID string) bool {
	return turnWSID == "" || turnWSID == w.currentWSID || (w.currentWSID == "" && len(w.byID) == 0)
}

type threadWorkspaceFacts struct {
	ModifiedFiles       []string
	FailedWriteFiles    []string
	AttemptedWriteFiles []string
	ReadFiles           []string
	ExternalRoots       []string
	RecentCommands      []string
	LatestPlan          []projection.PlanStep
}

type toolOutcome int

const (
	toolOutcomeSucceeded toolOutcome = iota
	toolOutcomeAttempted
	toolOutcomeFailed
)

func classifyToolOutcome(status string) toolOutcome {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "done", "ok", "success", "succeeded":
		return toolOutcomeSucceeded
	case "failed", "error", "cancelled", "canceled", "denied", "rejected":
		return toolOutcomeFailed
	default:
		return toolOutcomeAttempted
	}
}

var (
	patchFileLineRe = regexp.MustCompile(`(?m)^\*\*\*\s+(?:(?:Update|Add|Delete)\s+File|Move\s+to):\s+(.+?)\s*$`)
	absPathTokenRe  = regexp.MustCompile(`(?:^|[\s"'` + "`" + `(=:])(/(?:[^\s"'` + "`" + `,;)>\]}]+))`)
)

// recencySet tracks unique string keys ordered by their most recent touch.
type recencySet struct {
	seq   int
	order map[string]int
}

func newRecencySet() *recencySet {
	return &recencySet{order: make(map[string]int)}
}

func (r *recencySet) touch(key string) {
	r.seq++
	r.order[key] = r.seq
}

func (r *recencySet) touchAt(key string, seq int) {
	if seq > r.seq {
		r.seq = seq
	}
	r.order[key] = seq
}

func (r *recencySet) seqOf(key string) int {
	return r.order[key]
}

func (r *recencySet) has(key string) bool {
	_, ok := r.order[key]
	return ok
}

func (r *recencySet) newestFirst() []string {
	if len(r.order) == 0 {
		return nil
	}
	items := make([]string, 0, len(r.order))
	for k := range r.order {
		items = append(items, k)
	}
	sort.Slice(items, func(i, j int) bool {
		return r.order[items[i]] > r.order[items[j]]
	})
	return items
}

// extractThreadFacts deterministically derives complete objective workspace facts from
// canonical projection turns (Snapshots, Tools, and Plans) without invoking any model.
// No presentation truncation happens here; callers bound display length at render time.
func extractThreadFacts(turns []*projection.TurnView, cwd string, allowOutsideRoot string) threadWorkspaceFacts {
	return extractThreadFactsInContext(turns, workspacePathIndex{currentCWD: cwd}, allowOutsideRoot, true)
}

func extractThreadFactsInContext(turns []*projection.TurnView, wsIndex workspacePathIndex, allowOutsideRoot string, detectExtRoots bool) threadWorkspaceFacts {
	var facts threadWorkspaceFacts
	modSet := newRecencySet()
	failedWriteSet := newRecencySet()
	attemptedWriteSet := newRecencySet()
	readSet := newRecencySet()
	extSet := newRecencySet()
	var commands []string
	stepSeq := 0
	nextSeq := func() int {
		stepSeq++
		return stepSeq
	}

	recordPath := func(raw, baseCWD string, baseKnown, isCurrentWS, isWrite, fromExplicitKey bool, outcome toolOutcome) {
		if !filepath.IsAbs(strings.TrimSpace(raw)) && (!baseKnown || baseCWD == "") {
			return
		}
		norm := normalizeContextPath(raw, baseCWD, fromExplicitKey)
		if norm == "" {
			return
		}
		if allowOutsideRoot != "" && !isPathWithin(allowOutsideRoot, norm) {
			return
		}
		switch outcome {
		case toolOutcomeSucceeded:
			if isWrite {
				modSet.touchAt(norm, nextSeq())
			} else {
				readSet.touchAt(norm, nextSeq())
			}
			if detectExtRoots && isCurrentWS && baseCWD != "" && !isPathWithin(baseCWD, norm) && !isNoiseExternalPath(norm) {
				if root := detectExternalRoot(norm); root != "" {
					extSet.touchAt(root, nextSeq())
				}
			}
		case toolOutcomeFailed:
			if isWrite {
				failedWriteSet.touchAt(norm, nextSeq())
			}
		case toolOutcomeAttempted:
			if isWrite {
				attemptedWriteSet.touchAt(norm, nextSeq())
			}
		}
	}

	for _, t := range turns {
		if t == nil {
			continue
		}
		if len(t.Plan) > 0 {
			facts.LatestPlan = t.Plan
		}
		turnWSID := t.WorkspaceID
		if turnWSID == "" && t.Snapshot != nil {
			turnWSID = t.Snapshot.WorkspaceID
		}
		turnCWD, turnKnown := wsIndex.resolveTurnCWD(turnWSID)
		turnIsCurrentWS := wsIndex.isCurrentWorkspace(turnWSID)

		// Process tool calls before post-turn Snapshot so an interrupted/in-progress edit
		// that actually changed disk state is cleanly promoted to confirmed ModifiedFiles.
		for _, tv := range t.Tools {
			outcome := classifyToolOutcome(tv.Status)
			if isCommandTool(tv) {
				if detectExtRoots && outcome == toolOutcomeSucceeded && turnIsCurrentWS {
					if wd := extractToolWorkdir(tv); wd != "" {
						if filepath.IsAbs(wd) || (turnKnown && turnCWD != "") {
							if norm := normalizeContextPath(wd, turnCWD, true); norm != "" && turnCWD != "" && !isPathWithin(turnCWD, norm) && !isNoiseExternalPath(norm) {
								if allowOutsideRoot == "" || isPathWithin(allowOutsideRoot, norm) {
									if root := detectExternalRoot(norm); root != "" {
										extSet.touchAt(root, nextSeq())
									}
								}
							}
						}
					}
				}
				if summary := formatCommandEntry(tv); summary != "" {
					commands = append(commands, summary)
				}
				continue
			}
			toolCWD, toolKnown := turnCWD, turnKnown
			if wd := extractToolWorkdir(tv); wd != "" && filepath.IsAbs(wd) {
				toolCWD = filepath.Clean(wd)
				toolKnown = true
			}
			write := isWriteTool(tv)
			for _, p := range extractToolPaths(tv) {
				recordPath(p.path, toolCWD, toolKnown, turnIsCurrentWS, write || p.isWrite, p.explicit, outcome)
			}
		}

		if t.Snapshot != nil {
			snapWSID := t.Snapshot.WorkspaceID
			if snapWSID == "" {
				snapWSID = turnWSID
			}
			snapCWD, snapKnown := wsIndex.resolveTurnCWD(snapWSID)
			snapIsCurrentWS := wsIndex.isCurrentWorkspace(snapWSID)
			for _, f := range t.Snapshot.ChangedFiles {
				recordPath(f, snapCWD, snapKnown, snapIsCurrentWS, true, true, toolOutcomeSucceeded)
			}
		}
	}

	facts.ModifiedFiles = modSet.newestFirst()
	for _, p := range failedWriteSet.newestFirst() {
		if failedWriteSet.seqOf(p) > modSet.seqOf(p) {
			facts.FailedWriteFiles = append(facts.FailedWriteFiles, p)
		}
	}
	for _, p := range attemptedWriteSet.newestFirst() {
		if attemptedWriteSet.seqOf(p) > modSet.seqOf(p) && attemptedWriteSet.seqOf(p) > failedWriteSet.seqOf(p) {
			facts.AttemptedWriteFiles = append(facts.AttemptedWriteFiles, p)
		}
	}
	allReads := readSet.newestFirst()
	if len(allReads) > 0 {
		filteredReads := make([]string, 0, len(allReads))
		for _, p := range allReads {
			if !modSet.has(p) {
				filteredReads = append(filteredReads, p)
			}
		}
		facts.ReadFiles = filteredReads
	}
	facts.ExternalRoots = extSet.newestFirst()
	facts.RecentCommands = commands
	return facts
}

// extractModifiedFilesSince returns unique normalized file paths confirmed modified in turns[startIdx:endIdx].
func extractModifiedFilesSince(turns []*projection.TurnView, startIdx, endIdx int, wsIndex workspacePathIndex, allowOutsideRoot string) ([]string, []string) {
	if startIdx < 0 {
		startIdx = 0
	}
	if endIdx > len(turns) {
		endIdx = len(turns)
	}
	if startIdx >= endIdx {
		return nil, nil
	}
	facts := extractThreadFactsInContext(turns[startIdx:endIdx], wsIndex, allowOutsideRoot, true)
	return facts.ModifiedFiles, facts.ExternalRoots
}

func formatWorkspaceAnchor(info workspaceContextInfo, facts threadWorkspaceFacts) string {
	var lines []string
	if info.CWD != "" {
		if info.WorkspaceName != "" {
			lines = append(lines, fmt.Sprintf("- Bound workspace: %s (`%s`)", info.WorkspaceName, info.CWD))
		} else {
			lines = append(lines, fmt.Sprintf("- Bound working directory: `%s`", info.CWD))
		}
	}
	if !info.IsAdmin && info.WorkspaceRoot != "" {
		lines = append(lines, fmt.Sprintf("- Sandbox root: `%s` (only files inside this root are accessible)", info.WorkspaceRoot))
	}
	if len(facts.ExternalRoots) > 0 {
		extShown, extOmitted := capWithOmitted(facts.ExternalRoots, maxAnchorExternalRoots)
		suffix := ""
		if extOmitted > 0 {
			suffix = fmt.Sprintf(" (+%d more)", extOmitted)
		}
		lines = append(lines, fmt.Sprintf("- Active project paths outside bound CWD: %s%s (earlier turns operated here; use these exact absolute paths unless asked otherwise)", strings.Join(wrapCode(extShown), ", "), suffix))
	}
	if info.Git != nil && info.Git.IsRepo {
		gitLine := formatGitSummary(info.Git)
		if gitLine != "" {
			lines = append(lines, "- Git status (bound CWD): "+gitLine)
		}
	}
	if len(facts.ModifiedFiles) > 0 {
		modShown, modOmitted := capWithOmitted(facts.ModifiedFiles, maxAnchorModifiedFiles)
		lines = append(lines, "- Files modified earlier in this thread:")
		for _, p := range modShown {
			lines = append(lines, "  - "+displayContextPath(p, info.CWD))
		}
		if modOmitted > 0 {
			lines = append(lines, fmt.Sprintf("  - ... (+%d earlier modified files omitted)", modOmitted))
		}
	}
	if len(facts.FailedWriteFiles) > 0 {
		shown, omitted := capWithOmitted(facts.FailedWriteFiles, maxAnchorFailedWrites)
		items := make([]string, 0, len(shown))
		for _, p := range shown {
			items = append(items, displayContextPath(p, info.CWD))
		}
		suffix := ""
		if omitted > 0 {
			suffix = fmt.Sprintf(" (+%d more)", omitted)
		}
		lines = append(lines, "- Failed edit attempts (not confirmed applied): "+strings.Join(items, ", ")+suffix)
	}
	if len(facts.AttemptedWriteFiles) > 0 {
		shown, omitted := capWithOmitted(facts.AttemptedWriteFiles, maxAnchorFailedWrites)
		items := make([]string, 0, len(shown))
		for _, p := range shown {
			items = append(items, displayContextPath(p, info.CWD))
		}
		suffix := ""
		if omitted > 0 {
			suffix = fmt.Sprintf(" (+%d more)", omitted)
		}
		lines = append(lines, "- Unconfirmed edit attempts: "+strings.Join(items, ", ")+suffix)
	}
	if len(facts.ReadFiles) > 0 {
		readShown, readOmitted := capWithOmitted(facts.ReadFiles, maxAnchorReadFiles)
		shown := make([]string, 0, len(readShown))
		for _, p := range readShown {
			shown = append(shown, displayContextPath(p, info.CWD))
		}
		suffix := ""
		if readOmitted > 0 {
			suffix = fmt.Sprintf(" (+%d more)", readOmitted)
		}
		lines = append(lines, "- Key files inspected: "+strings.Join(shown, ", ")+suffix)
	}
	if len(facts.RecentCommands) > 0 {
		cmds := facts.RecentCommands
		if len(cmds) > maxAnchorCommands {
			cmds = cmds[len(cmds)-maxAnchorCommands:]
		}
		lines = append(lines, "- Recent commands:")
		for _, cmd := range cmds {
			lines = append(lines, "  - "+cmd)
		}
	}
	if len(facts.LatestPlan) > 0 {
		lines = append(lines, "- Current task plan:")
		for _, step := range facts.LatestPlan {
			status := strings.TrimSpace(step.Status)
			if status == "" {
				status = "pending"
			}
			lines = append(lines, fmt.Sprintf("  - [%s] %s", status, truncateContextBody(strings.TrimSpace(step.Content), 160)))
		}
	}
	return strings.Join(lines, "\n")
}

func formatGitSummary(g *workspace.GitStatus) string {
	if g == nil || !g.IsRepo {
		return ""
	}
	branch := g.Branch
	if branch == "" {
		branch = "detached"
	}
	if g.HeadOID != "" {
		branch += " @ " + g.HeadOID
	}
	if g.Clean {
		return branch + " (clean)"
	}
	var counts []string
	if len(g.Staged) > 0 {
		counts = append(counts, fmt.Sprintf("%d staged", len(g.Staged)))
	}
	if len(g.Modified) > 0 {
		counts = append(counts, fmt.Sprintf("%d modified", len(g.Modified)))
	}
	if len(g.Untrack) > 0 {
		counts = append(counts, fmt.Sprintf("%d untracked", len(g.Untrack)))
	}
	var sample []string
	seen := map[string]bool{}
	for _, list := range [][]workspace.GitFileItem{g.Staged, g.Modified, g.Untrack} {
		for _, item := range list {
			if len(sample) >= 8 {
				break
			}
			if !seen[item.Path] {
				seen[item.Path] = true
				sample = append(sample, item.Path)
			}
		}
	}
	summary := fmt.Sprintf("%s (%s)", branch, strings.Join(counts, ", "))
	if len(sample) > 0 {
		summary += ": " + strings.Join(sample, ", ")
	}
	return summary
}

type formattedTurn struct {
	roleLabel  string
	body       string
	actions    string
	full       string
	fullRunes  int
	indexLine  string
	indexRunes int
}

func renderTurnText(roleLabel, body, actions string) string {
	if body != "" {
		if actions != "" {
			return roleLabel + ": " + body + "\n" + actions
		}
		return roleLabel + ": " + body
	}
	return roleLabel + ": " + actions
}

// withBudget compresses only the prose body (via head+tail) so roleLabel and
// [Actions: ...] trails are preserved intact when a single turn must shrink.
func (ft formattedTurn) withBudget(budget int) (string, int) {
	if ft.fullRunes <= budget {
		return ft.full, ft.fullRunes
	}
	overhead := utf8.RuneCountInString(ft.roleLabel) + 2
	if ft.actions != "" {
		overhead += 1 + utf8.RuneCountInString(ft.actions)
	}
	bodyBudget := budget - overhead
	if ft.body == "" || bodyBudget < 80 {
		text := truncateContextBody(ft.full, budget)
		return text, utf8.RuneCountInString(text)
	}
	trimmedBody := truncateHeadTail(ft.body, bodyBudget)
	text := renderTurnText(ft.roleLabel, trimmedBody, ft.actions)
	return text, utf8.RuneCountInString(text)
}

// turnRecipient scopes assistant-message visibility for group-routing protocol
// tags and private host notes so private spans never leak to non-target agents.
type turnRecipient struct {
	groupThread   bool
	recipientID   string
	recipientName string
}

// formatTurnsBudgeted deterministically packs turns[startIdx:endIdx] within maxRunes.
// When all turns fit within maxRunes, every turn is preserved verbatim (zero premature
// per-turn truncation). Only when total history exceeds maxRunes does it apply
// Head + Index + Tail compression with head+tail preservation for oversized single turns.
func formatTurnsBudgeted(turns []*projection.TurnView, startIdx, endIdx int, cwd, allowOutsideRoot string, maxRunes int) string {
	return formatTurnsBudgetedForRecipientInContext(turns, startIdx, endIdx, workspacePathIndex{currentCWD: cwd}, allowOutsideRoot, maxRunes, turnRecipient{})
}

func formatTurnsBudgetedInContext(turns []*projection.TurnView, startIdx, endIdx int, wsIndex workspacePathIndex, allowOutsideRoot string, maxRunes int) string {
	return formatTurnsBudgetedForRecipientInContext(turns, startIdx, endIdx, wsIndex, allowOutsideRoot, maxRunes, turnRecipient{})
}

func formatTurnsBudgetedForRecipientInContext(turns []*projection.TurnView, startIdx, endIdx int, wsIndex workspacePathIndex, allowOutsideRoot string, maxRunes int, rec turnRecipient) string {
	if startIdx < 0 {
		startIdx = 0
	}
	if endIdx > len(turns) {
		endIdx = len(turns)
	}
	if startIdx >= endIdx || maxRunes <= 0 {
		return ""
	}

	entries := make([]formattedTurn, 0, endIdx-startIdx)
	totalRunes := 0
	for i := startIdx; i < endIdx; i++ {
		ft, ok := buildFormattedTurnInContext(turns[i], wsIndex, allowOutsideRoot, rec)
		if !ok {
			continue
		}
		if len(entries) > 0 {
			totalRunes += 2 // "\n\n" separator between adjacent turns
		}
		entries = append(entries, ft)
		totalRunes += ft.fullRunes
	}
	if len(entries) == 0 {
		return ""
	}

	if totalRunes <= maxRunes {
		out := make([]string, len(entries))
		for i, e := range entries {
			out[i] = e.full
		}
		return strings.Join(out, "\n\n")
	}

	// Budgeted Head + Index + Tail compression for long conversations.
	headBudget := headHistoryMaxRunes
	if maxHead := maxRunes / 5; headBudget > maxHead {
		headBudget = maxHead
	}
	indexBudget := indexHistoryMaxRunes
	if maxIdx := maxRunes / 6; indexBudget > maxIdx {
		indexBudget = maxIdx
	}

	// 1. Head: keep earliest turns (up to 4 turns) so original requirements never vanish.
	headEnd := 0
	headUsed := 0
	maxHeadCount := 4
	if len(entries)-1 < maxHeadCount {
		maxHeadCount = len(entries) - 1
	}
	var headSections []string
	for headEnd < maxHeadCount {
		e := entries[headEnd]
		sep := 0
		if headEnd > 0 {
			sep = 2
		}
		if headEnd > 0 && headUsed+sep+e.fullRunes > headBudget {
			break
		}
		if headEnd == 0 && e.fullRunes > headBudget && headBudget > 200 {
			trimmed, n := e.withBudget(headBudget)
			headSections = append(headSections, trimmed)
			headUsed += n
			headEnd++
			break
		}
		headSections = append(headSections, e.full)
		headUsed += sep + e.fullRunes
		headEnd++
	}

	// 2. Tail: fill remaining budget from newest turns backward. In overflow mode,
	// apply a fair-share soft cap when multiple turns remain so one giant turn
	// cannot evict all neighboring recent turns.
	headSep := 0
	if len(headSections) > 0 {
		headSep = 2
	}
	tailBudget := maxRunes - headUsed - headSep - indexBudget - 2
	if tailBudget < maxRunes/2 {
		tailBudget = maxRunes - headUsed - headSep
	}
	perTurnCap := overflowTurnSoftCap
	if len(entries)-headEnd <= 1 || perTurnCap > tailBudget {
		perTurnCap = tailBudget
	}
	tailStart := len(entries)
	tailUsed := 0
	var tailRev []string
	for i := len(entries) - 1; i >= headEnd; i-- {
		e := entries[i]
		candText, candRunes := e.full, e.fullRunes
		if candRunes > perTurnCap {
			candText, candRunes = e.withBudget(perTurnCap)
		}
		sep := 0
		if len(tailRev) > 0 {
			sep = 2
		}
		if tailStart < len(entries) && tailUsed+sep+candRunes > tailBudget {
			break
		}
		if tailStart == len(entries) && candRunes > tailBudget && tailBudget > 200 {
			candText, candRunes = e.withBudget(tailBudget)
			tailRev = append(tailRev, candText)
			tailUsed += candRunes
			tailStart = i
			break
		}
		tailRev = append(tailRev, candText)
		tailUsed += sep + candRunes
		tailStart = i
	}

	sections := make([]string, 0, len(headSections)+1+len(tailRev))
	sections = append(sections, headSections...)

	// 3. Middle index: condense skipped turns [headEnd, tailStart) into 1-line summaries.
	if headEnd < tailStart {
		mid := entries[headEnd:tailStart]
		joinSeps := 0
		if len(headSections) > 0 {
			joinSeps += 2
		}
		if len(tailRev) > 0 {
			joinSeps += 2
		}
		remaining := maxRunes - headUsed - tailUsed - joinSeps
		if remaining > indexBudget {
			remaining = indexBudget
		}
		if remaining > 120 {
			var lines []string
			used := 0
			omitted := 0
			for i := len(mid) - 1; i >= 0; i-- {
				line := mid[i].indexLine
				r := mid[i].indexRunes + 1
				if len(lines) > 0 && used+r > remaining {
					omitted = i + 1
					break
				}
				lines = append(lines, line)
				used += r
			}
			for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
				lines[i], lines[j] = lines[j], lines[i]
			}
			header := fmt.Sprintf("[Earlier Turns Condensed: %d turns]", len(mid))
			if omitted > 0 {
				lines = append([]string{fmt.Sprintf("- ... (%d older turns omitted)", omitted)}, lines...)
			}
			sections = append(sections, header+"\n"+strings.Join(lines, "\n"))
		} else {
			sections = append(sections, fmt.Sprintf("[Earlier Turns Condensed: %d turns omitted due to context budget]", len(mid)))
		}
	}

	for i := len(tailRev) - 1; i >= 0; i-- {
		sections = append(sections, tailRev[i])
	}
	return strings.Join(sections, "\n\n")
}

func formatTurnContentForRecipient(t *projection.TurnView, rec turnRecipient) string {
	if t == nil {
		return ""
	}
	if !rec.groupThread || t.Role == "user" {
		return strings.TrimSpace(t.Content)
	}
	public := grouprouting.StripProtocolTags(t.Content)
	route := grouprouting.Parse(t.Content)
	if len(route.Bcc) == 0 {
		return public
	}

	isSender := t.ActorID != "" && rec.recipientID != "" && strings.EqualFold(t.ActorID, rec.recipientID)
	var privateNotes []string
	for _, bcc := range route.Bcc {
		note := strings.TrimSpace(bcc.Content)
		if note == "" {
			continue
		}
		if isSender {
			privateNotes = append(privateNotes, fmt.Sprintf("[Private Note to %s]\n%s", strings.Join(bcc.Targets, ", "), note))
			continue
		}
		if matchesRecipientTarget(bcc.Targets, rec.recipientID, rec.recipientName) {
			privateNotes = append(privateNotes, "[Private Note to You]\n"+note)
		}
	}
	if len(privateNotes) == 0 {
		return public
	}
	if public == "" {
		return strings.Join(privateNotes, "\n\n")
	}
	return public + "\n\n" + strings.Join(privateNotes, "\n\n")
}

func matchesRecipientTarget(targets []string, recipientID, recipientName string) bool {
	recID := strings.TrimSpace(recipientID)
	recName := strings.TrimSpace(recipientName)
	for _, raw := range targets {
		target := strings.TrimSpace(raw)
		if target == "" {
			continue
		}
		if recID != "" && strings.EqualFold(target, recID) {
			return true
		}
		if recName != "" && strings.EqualFold(target, recName) {
			return true
		}
	}
	return false
}

func buildFormattedTurnInContext(t *projection.TurnView, wsIndex workspacePathIndex, allowOutsideRoot string, rec turnRecipient) (formattedTurn, bool) {
	if t == nil {
		return formattedTurn{}, false
	}
	body := formatTurnContentForRecipient(t, rec)
	actions := summarizeTurnActionsInContext(t, wsIndex, allowOutsideRoot)
	if body == "" && actions == "" {
		return formattedTurn{}, false
	}
	roleLabel := "User"
	if t.Role != "user" {
		roleLabel = "Assistant"
		if t.ActorName != "" {
			roleLabel = "Assistant (" + t.ActorName + ")"
		}
	}
	entry := renderTurnText(roleLabel, body, actions)

	firstLine := firstNonEmptyLine(body)
	if firstLine != "" {
		firstLine = truncateContextBody(firstLine, 100)
	}
	indexLine := "- " + roleLabel + ":"
	if firstLine != "" {
		indexLine += " " + firstLine
	}
	if actions != "" {
		indexLine += " " + truncateContextBody(actions, 140)
	}
	return formattedTurn{
		roleLabel:  roleLabel,
		body:       body,
		actions:    actions,
		full:       entry,
		fullRunes:  utf8.RuneCountInString(entry),
		indexLine:  indexLine,
		indexRunes: utf8.RuneCountInString(indexLine),
	}, true
}

func summarizeTurnActionsInContext(t *projection.TurnView, wsIndex workspacePathIndex, allowOutsideRoot string) string {
	if t == nil || (len(t.Tools) == 0 && t.Snapshot == nil) {
		return ""
	}
	facts := extractThreadFactsInContext([]*projection.TurnView{t}, wsIndex, allowOutsideRoot, false)
	var parts []string
	formatPathGroup := func(prefix string, paths []string, limit int) {
		if len(paths) == 0 {
			return
		}
		shown := make([]string, 0, minInt(len(paths), limit))
		for i, p := range paths {
			if i >= limit {
				break
			}
			shown = append(shown, displayContextPath(p, wsIndex.currentCWD))
		}
		suffix := ""
		if len(paths) > limit {
			suffix = fmt.Sprintf(" (+%d)", len(paths)-limit)
		}
		parts = append(parts, prefix+" "+strings.Join(shown, ", ")+suffix)
	}
	formatPathGroup("edited", facts.ModifiedFiles, 4)
	formatPathGroup("edit failed", facts.FailedWriteFiles, 3)
	formatPathGroup("edit unconfirmed", facts.AttemptedWriteFiles, 3)
	if len(facts.RecentCommands) > 0 {
		shown := facts.RecentCommands
		if len(shown) > 2 {
			shown = shown[len(shown)-2:]
		}
		parts = append(parts, "cmd "+strings.Join(shown, "; "))
	}
	if len(facts.ModifiedFiles) == 0 && len(facts.FailedWriteFiles) == 0 && len(facts.AttemptedWriteFiles) == 0 && len(facts.RecentCommands) == 0 {
		formatPathGroup("read", facts.ReadFiles, 3)
	}
	if len(parts) == 0 {
		return ""
	}
	return "[Actions: " + truncateContextBody(strings.Join(parts, " | "), maxTurnActionsRunes) + "]"
}

type extractedToolPath struct {
	path     string
	isWrite  bool
	explicit bool
}

var (
	writePathKeys = map[string]bool{
		"targetfile": true, "target_file": true, "destination": true, "new_path": true,
		"output_path": true, "outputfile": true,
	}
	anyPathKeys = map[string]bool{
		"path": true, "file_path": true, "filepath": true, "absolute_path": true,
		"absolutepath": true, "filename": true, "file": true, "source": true,
		"old_path": true, "searchpath": true, "directorypath": true,
	}
	workdirKeys = map[string]bool{
		"cwd": true, "workdir": true, "working_directory": true, "directory": true, "dir": true, "root": true,
	}
)

func extractToolPaths(tv projection.ToolView) []extractedToolPath {
	var out []extractedToolPath
	if m, ok := tv.RawInput.(map[string]any); ok {
		collectPathsFromMap(m, &out, 0)
	} else if s, ok := tv.RawInput.(string); ok {
		collectPathsFromPatchOrText(s, &out)
	}
	// Fall back to absolute paths embedded in tool titles (e.g. "Edited /abs/path/foo.go").
	if len(out) == 0 && tv.Title != "" {
		for _, match := range absPathTokenRe.FindAllStringSubmatch(tv.Title, 4) {
			if len(match) > 1 {
				out = append(out, extractedToolPath{path: match[1], explicit: false})
			}
		}
	}
	return out
}

func collectPathsFromMap(m map[string]any, out *[]extractedToolPath, depth int) {
	if depth > 3 {
		return
	}
	for k, v := range m {
		lk := strings.ToLower(strings.TrimSpace(k))
		switch val := v.(type) {
		case string:
			if writePathKeys[lk] {
				*out = append(*out, extractedToolPath{path: val, isWrite: true, explicit: true})
			} else if anyPathKeys[lk] {
				*out = append(*out, extractedToolPath{path: val, explicit: true})
			} else if lk == "patch" || lk == "input" || lk == "diff" {
				collectPathsFromPatchOrText(val, out)
			}
		case []any:
			if lk == "files" || lk == "paths" || lk == "target_files" {
				for _, item := range val {
					switch it := item.(type) {
					case string:
						*out = append(*out, extractedToolPath{path: it, explicit: true})
					case map[string]any:
						collectPathsFromMap(it, out, depth+1)
					}
				}
			}
		case map[string]any:
			collectPathsFromMap(val, out, depth+1)
		}
	}
}

func collectPathsFromPatchOrText(text string, out *[]extractedToolPath) {
	for _, match := range patchFileLineRe.FindAllStringSubmatch(text, -1) {
		if len(match) > 1 {
			*out = append(*out, extractedToolPath{path: strings.TrimSpace(match[1]), isWrite: true, explicit: true})
		}
	}
}

func extractToolWorkdir(tv projection.ToolView) string {
	m, ok := tv.RawInput.(map[string]any)
	if !ok {
		return ""
	}
	for k, v := range m {
		if workdirKeys[strings.ToLower(strings.TrimSpace(k))] {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func formatCommandEntry(tv projection.ToolView) string {
	cmd := ""
	if m, ok := tv.RawInput.(map[string]any); ok {
		for _, k := range []string{"CommandLine", "command", "cmd", "script"} {
			if raw, exists := m[k]; exists {
				if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
					cmd = strings.TrimSpace(s)
					break
				}
			}
		}
	}
	if cmd == "" {
		cmd = strings.TrimSpace(tv.Title)
	}
	if cmd == "" {
		return ""
	}
	cmd = strings.Join(strings.Fields(firstNonEmptyLine(cmd)), " ")
	cmd = truncateContextBody(cmd, 96)
	status := strings.ToLower(strings.TrimSpace(tv.Status))
	switch status {
	case "failed", "error":
		return fmt.Sprintf("`%s` -> failed", cmd)
	case "completed", "done", "ok":
		return fmt.Sprintf("`%s` -> ok", cmd)
	default:
		if status != "" {
			return fmt.Sprintf("`%s` -> %s", cmd, status)
		}
		return fmt.Sprintf("`%s`", cmd)
	}
}

func isWriteTool(tv projection.ToolView) bool {
	switch strings.ToLower(strings.TrimSpace(tv.Kind)) {
	case "edit", "delete", "move":
		return true
	}
	title := strings.ToLower(tv.Title)
	for _, kw := range []string{
		"write_file", "edit_file", "apply_patch", "replace_file", "multi_replace",
		"write_to_file", "create_file", "delete_file", "edited ", "wrote ", "created ",
		"patched ", "updated ",
	} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func isReadTool(tv projection.ToolView) bool {
	switch strings.ToLower(strings.TrimSpace(tv.Kind)) {
	case "read", "search":
		return true
	}
	title := strings.ToLower(tv.Title)
	for _, kw := range []string{
		"read_file", "view_file", "grep", "find_by_name", "list_dir", "glob", "read ",
	} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func isCommandTool(tv projection.ToolView) bool {
	if strings.EqualFold(strings.TrimSpace(tv.Kind), "execute") {
		return true
	}
	if m, ok := tv.RawInput.(map[string]any); ok {
		for _, k := range []string{"CommandLine", "command", "cmd"} {
			if _, exists := m[k]; exists {
				return true
			}
		}
	}
	title := strings.ToLower(tv.Title)
	for _, kw := range []string{"run_command", "bash", "shell", "terminal"} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func normalizeContextPath(raw, cwd string, explicit bool) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`+"`")
	s = strings.TrimRight(s, ".,;:)")
	if s == "" || len(s) > 512 || strings.ContainsAny(s, "\n\r\t\x00\"'`{};|<>?*") || strings.Contains(s, ": ") {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "file://") {
		return ""
	}
	if s == "." || s == ".." || s == "/" {
		return ""
	}
	if filepath.IsAbs(s) {
		return filepath.Clean(s)
	}
	if !explicit && !strings.Contains(s, "/") && !strings.Contains(s, ".") {
		return ""
	}
	if cwd == "" {
		return filepath.Clean(s)
	}
	return filepath.Clean(filepath.Join(cwd, s))
}

func isNoiseExternalPath(absPath string) bool {
	if !filepath.IsAbs(absPath) {
		return false
	}
	clean := filepath.Clean(absPath)
	if clean == "/" || clean == "/tmp" || clean == "/var" || clean == "/var/tmp" {
		return true
	}
	for _, prefix := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/dev", "/proc", "/sys", "/run", "/opt"} {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return true
		}
	}
	for _, seg := range []string{"/.gemini/", "/.cache/", "/.local/state/", "/.config/"} {
		if strings.Contains(clean, seg) {
			return true
		}
	}
	return false
}

func isPathWithin(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func detectExternalRoot(absPath string) string {
	if !filepath.IsAbs(absPath) || isNoiseExternalPath(absPath) {
		return ""
	}
	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		homeDir = filepath.Clean(homeDir)
	}
	cur := filepath.Clean(absPath)
	if info, err := os.Stat(cur); err == nil && !info.IsDir() {
		cur = filepath.Dir(cur)
	} else if err != nil && filepath.Ext(cur) != "" {
		cur = filepath.Dir(cur)
	}
	dir := cur
	for depth := 0; depth < 6; depth++ {
		if dir == "/" || dir == "." || dir == "" || dir == "/home" || dir == "/Users" || (homeDir != "" && dir == homeDir) {
			break
		}
		for _, marker := range []string{".git", "go.mod", "package.json", "Cargo.toml", "pyproject.toml"} {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if cur == "/" || cur == "/home" || cur == "/Users" || (homeDir != "" && cur == homeDir) {
		return ""
	}
	return cur
}

func displayContextPath(absPath, cwd string) string {
	if cwd != "" && isPathWithin(cwd, absPath) {
		if rel, err := filepath.Rel(filepath.Clean(cwd), filepath.Clean(absPath)); err == nil && rel != "." && rel != "" {
			return filepath.ToSlash(rel)
		}
	}
	return absPath
}

func wrapCode(items []string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = "`" + s + "`"
	}
	return out
}

func capWithOmitted(items []string, limit int) ([]string, int) {
	if limit <= 0 || len(items) <= limit {
		return items, 0
	}
	return items[:limit], len(items) - limit
}

// truncateHeadTail preserves both opening context (60%) and closing instructions (40%)
// when an oversized single message must be compressed to fit within maxRunes.
func truncateHeadTail(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	const markerReserve = 36
	if maxRunes < 80 || maxRunes <= markerReserve+40 {
		return truncateContextBody(s, maxRunes)
	}
	usable := maxRunes - markerReserve
	headN := (usable * 60) / 100
	tailN := usable - headN
	omitted := len(runes) - headN - tailN
	if omitted <= 0 {
		return s
	}
	return string(runes[:headN]) + fmt.Sprintf("\n…(%d chars omitted)…\n", omitted) + string(runes[len(runes)-tailN:])
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
