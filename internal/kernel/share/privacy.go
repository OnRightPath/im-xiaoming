package share

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/store"
)

var privatePath = regexp.MustCompile(`(?i)(?:~/|/(?:etc|home|users|root|private|var|tmp|mnt|media|opt|srv|run)/|[a-z]:[\\/]users[\\/])[^\s"'<>，。；）)]+`)

// RedactText is shared by the HTTP timeline, relay, history prompts and copies.
func RedactText(text string, roots ...string) string {
	for _, root := range roots {
		if root = strings.TrimSpace(root); root != "" && root != "/" && root != "." {
			text = strings.ReplaceAll(text, root, "[workspace]")
		}
	}
	return privatePath.ReplaceAllString(text, "[path]")
}

// ThreadPayload strips owner-only execution and review state for both updates and bootstrap.
func ThreadPayload(th *projection.ThreadView, owner *store.UserRecord, wsName, perm, source string, sharedWith []ParticipantView, summary *SummaryView) map[string]any {
	cp := *th
	cp.Title = RedactText(th.Title)
	cp.Queue = slices.Clone(th.Queue)
	for i := range cp.Queue {
		cp.Queue[i].Content = RedactText(cp.Queue[i].Content)
	}
	cp.ACPSessionID = ""
	cp.ACPSessions = nil
	cp.Directory = nil
	cp.SavedTrees = nil
	cp.PendingWrite = ""
	cp.GuestPhase = ""
	cp.WriteNotice = ""
	cp.ReviewedSeq = 0
	b, _ := json.Marshal(cp)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	m["ownerUserId"] = owner.ID
	m["ownerUsername"] = owner.Username
	m["ownerName"] = DisplayName(owner)
	m["workspaceName"] = RedactText(wsName)
	m["sharePermission"] = perm
	m["shareSource"] = source
	m["isShared"] = true
	m["sharedWith"] = sharedWith
	if summary != nil {
		m["summary"] = summary
	}
	return m
}

// ToolSummary intentionally omits arguments, output and filesystem context.
// Titles may contain the entire command, so use only the structured tool kind.
func ToolSummary(tool projection.ToolView) projection.ToolView {
	return projection.ToolView{
		ToolCallID: tool.ToolCallID, ParentToolCallID: tool.ParentToolCallID,
		Kind: tool.Kind, Title: tool.Kind, Status: tool.Status,
	}
}

func PermissionSummary(p projection.PermissionView) projection.PermissionView {
	p.Project, p.RawInput = nil, nil
	p.Title = RedactText(p.Title)
	p.Options = slices.Clone(p.Options)
	for i, opt := range p.Options {
		name, _ := opt["name"].(string)
		p.Options[i] = map[string]any{"optionId": opt["optionId"], "kind": opt["kind"], "name": RedactText(name)}
	}
	return p
}

// TurnSummary projects an already authorized native turn without mutating the owner's data.
func TurnSummary(turn *projection.TurnView) *projection.TurnView {
	cp := *turn
	cp.Content = RedactText(cp.Content)
	cp.Patch, cp.Snapshot, cp.AskCards = nil, nil, nil
	cp.TextSource = projection.TurnSource{}
	cp.Thinking, cp.HasThinking, cp.ThinkingOmitted = "", false, false
	cp.Blocks = nil
	for _, block := range turn.Blocks {
		if block.Kind == "thought" {
			continue
		}
		block.Text = RedactText(block.Text)
		cp.Blocks = append(cp.Blocks, block)
	}
	cp.Tools = slices.Clone(turn.Tools)
	for i, tool := range cp.Tools {
		cp.Tools[i] = ToolSummary(tool)
	}
	cp.Permissions = slices.Clone(turn.Permissions)
	for i, p := range cp.Permissions {
		cp.Permissions[i] = PermissionSummary(p)
	}
	cp.Plan = slices.Clone(turn.Plan)
	for i := range cp.Plan {
		cp.Plan[i].Content = RedactText(cp.Plan[i].Content)
	}
	return &cp
}

// RedactDelta carries just enough context to recognize a path split across
// stream frames. A synthetic prefix stands in for an already hidden path.
func RedactDelta(previous, text string) (string, string) {
	const hidden = "~/x"
	full := previous + text
	cursor, lastEnd := len(previous), 0
	var out strings.Builder
	for _, match := range privatePath.FindAllStringIndex(full, -1) {
		if match[0] >= cursor {
			out.WriteString(full[cursor:match[0]])
		}
		if previous != hidden || match[0] != 0 {
			out.WriteString("[path]")
		}
		cursor, lastEnd = match[1], match[1]
		if cursor == len(full) {
			return out.String(), hidden
		}
	}
	out.WriteString(full[cursor:])
	// The longest recognized prefix is a Windows user directory.
	tail := full[max(lastEnd, len(full)-12):]
	return out.String(), strings.Clone(tail)
}
