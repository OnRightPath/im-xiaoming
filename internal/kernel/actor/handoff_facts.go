package actor

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
)

const (
	maxAnchorModifiedFiles = 20
	maxDeltaModifiedFiles  = 50
	maxAnchorFailedWrites  = 10
	maxAnchorReadFiles     = 12
	maxAnchorCommands      = 5
	maxAnchorExternalRoots = 4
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

// recencySet tracks unique string keys ordered by their most recent touch.
type recencySet struct {
	seq   int
	order map[string]int
}

func newRecencySet() *recencySet {
	return &recencySet{order: make(map[string]int)}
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
		if allowOutsideRoot != "" && !tenant.IsPathWithin(allowOutsideRoot, norm) {
			return
		}
		switch outcome {
		case toolOutcomeSucceeded:
			if isWrite {
				modSet.touchAt(norm, nextSeq())
			} else {
				readSet.touchAt(norm, nextSeq())
			}
			if detectExtRoots && isCurrentWS && baseCWD != "" && !tenant.IsPathWithin(baseCWD, norm) && !isNoiseExternalPath(norm) {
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
							if norm := normalizeContextPath(wd, turnCWD, true); norm != "" && turnCWD != "" && !tenant.IsPathWithin(turnCWD, norm) && !isNoiseExternalPath(norm) {
								if allowOutsideRoot == "" || tenant.IsPathWithin(allowOutsideRoot, norm) {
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
