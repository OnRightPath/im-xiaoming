package actor

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/pkg/grouprouting"
)

const (
	freshHistoryMaxRunes = 24000
	deltaHistoryMaxRunes = 12000
	peerRepliesMaxRunes  = 8000
	overflowTurnSoftCap  = 5000 // applied only when total history exceeds budget
	headHistoryMaxTurns  = 4
	headHistoryMaxRunes  = 4500
	indexHistoryMaxRunes = 3500
	maxTurnActionsRunes  = 360
)

type formattedTurn struct {
	roleLabel  string
	body       string
	actions    string
	full       string
	fullRunes  int
	tailRunes  int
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

	history := promptHistory{ws: wsIndex, root: allowOutsideRoot, recipient: rec}
	text, _ := history.format(context.Background(), turns[startIdx:endIdx], maxRunes)
	return text
}

type promptHistory struct {
	crossTenant bool
	page        projection.TimelinePage
	ws          workspacePathIndex
	root        string
	recipient   turnRecipient
}

// The first messages and newest replies can contribute full text. Once a
// newer suffix fills the entire budget even after per-turn compression, the
// older rows in the middle can only contribute their one-line summaries.
func (h promptHistory) format(ctx context.Context, turns []*projection.TurnView, maxRunes int) (string, error) {
	if len(turns) == 0 || maxRunes <= 0 {
		return "", nil
	}
	entries := make([]formattedTurn, 0, len(turns))
	totalRunes, tailRunes := 0, 0
	firstTail := headHistoryMaxTurns
	err := h.page.VisitText(ctx, turns, func(t *projection.TurnView) bool {
		if h.crossTenant {
			t = share.TurnSummary(t)
		}
		ft, ok := buildFormattedTurnInContext(t, h.ws, h.root, h.recipient)
		if !ok {
			return true
		}
		if len(entries) > 0 {
			totalRunes += 2
		}
		totalRunes += ft.fullRunes
		entries = append(entries, ft)
		if len(entries) <= headHistoryMaxTurns {
			return true
		}
		last := &entries[len(entries)-1]
		_, last.tailRunes = last.withBudget(overflowTurnSoftCap)
		tailRunes += last.tailRunes
		for tailRunes-entries[firstTail].tailRunes >= maxRunes {
			old := &entries[firstTail]
			tailRunes -= old.tailRunes
			old.body, old.full, old.actions = "", "", ""
			firstTail++
		}
		return true
	})
	if err != nil {
		return "", err
	}
	return packHistory(entries, totalRunes, maxRunes), nil
}

func packHistory(entries []formattedTurn, totalRunes, maxRunes int) string {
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
	maxHeadCount := headHistoryMaxTurns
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
	if t.Role == "user" {
		if strings.TrimSpace(t.SenderName) != "" {
			roleLabel = "User (" + strings.TrimSpace(t.SenderName) + ")"
		}
	} else {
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
		shown := make([]string, 0, min(len(paths), limit))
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
