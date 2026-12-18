package actor

import (
	"fmt"
	"sort"
	"strings"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/pkg/grouprouting"
	"im-xiaoming/internal/store"
)

const defaultMaxAgentRelayHops = 8

type relayTurnContext struct {
	fromAgentID   string
	fromAgentName string
	hop           int
	maxHops       int
}

// formatAgentCollaborationGuide produces a compact peer roster and handoff rule so any
// agent knows which peer @agentId values exist and how to delegate work cleanly without
// accidental mid-sentence triggers. Returns "" when no callable peers exist.
func formatAgentCollaborationGuide(selfID string, candidates []*store.AgentRecord) string {
	var peers []string
	for _, ag := range candidates {
		if ag == nil || ag.IsIsolated() || strings.EqualFold(strings.TrimSpace(ag.ID), strings.TrimSpace(selfID)) {
			continue
		}
		id := strings.TrimSpace(ag.ID)
		if id == "" {
			continue
		}
		desc := strings.TrimSpace(ag.Name)
		spec := strings.TrimSpace(ag.Specialty)
		switch {
		case desc != "" && !strings.EqualFold(desc, id) && spec != "":
			peers = append(peers, fmt.Sprintf("- `@%s` (%s — %s)", id, desc, spec))
		case desc != "" && !strings.EqualFold(desc, id):
			peers = append(peers, fmt.Sprintf("- `@%s` (%s)", id, desc))
		case spec != "":
			peers = append(peers, fmt.Sprintf("- `@%s` (%s)", id, spec))
		default:
			peers = append(peers, fmt.Sprintf("- `@%s`", id))
		}
	}
	if len(peers) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Agent Collaboration · 同行协作点名]\n")
	b.WriteString("Callable peer agents in this thread:\n")
	b.WriteString(strings.Join(peers, "\n"))
	b.WriteString("\nRules:\n")
	b.WriteString("- To delegate or hand off work to a peer agent, start a dedicated line with `@<agentId>` (exact ID from above) followed by a concrete request.\n")
	b.WriteString("- Only put `@<agentId>` at the start of a line when you actually want that agent to run next; when referring to a peer in prose without invoking them, mention them mid-sentence or wrap in backticks.\n")
	b.WriteString("- When the work is complete or requires user input, reply directly to the user without any line-starting `@<agentId>`.")
	return b.String()
}

func peerRosterSignature(selfID string, candidates []*store.AgentRecord) string {
	var ids []string
	for _, ag := range candidates {
		if ag == nil || ag.IsIsolated() || strings.EqualFold(strings.TrimSpace(ag.ID), strings.TrimSpace(selfID)) {
			continue
		}
		if id := strings.TrimSpace(ag.ID); id != "" {
			ids = append(ids, strings.ToLower(id))
		}
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

func formatRelayHandoffBlock(relay *relayTurnContext) string {
	if relay == nil {
		return ""
	}
	fromLabel := "@" + relay.fromAgentID
	if name := strings.TrimSpace(relay.fromAgentName); name != "" && !strings.EqualFold(name, relay.fromAgentID) {
		fromLabel = fmt.Sprintf("@%s (%s)", relay.fromAgentID, name)
	}
	if relay.maxHops > 0 && relay.hop >= relay.maxHops {
		return fmt.Sprintf(
			"[Handoff From %s — Final Autonomous Hop %d/%d]\n"+
				"%s handed off work to you above. This is the final automatic handoff hop for this user message: "+
				"finish what you can and report the result or any remaining blockers directly to the user (further `@<agentId>` handoffs will not auto-run).",
			fromLabel, relay.hop, relay.maxHops, fromLabel,
		)
	}
	return fmt.Sprintf(
		"[Handoff From %s — Hop %d/%d]\n"+
			"%s handed off work to you above. Complete your part, then either:\n"+
			"- Start a dedicated line with `@<agentId> <request>` to hand back or delegate to another peer, or\n"+
			"- Reply directly to the user without a line-starting `@<agentId>` when the task is complete or needs user input.",
		fromLabel, relay.hop, relay.maxHops, fromLabel,
	)
}

func findCallableAgent(agents []*store.AgentRecord, id string) *store.AgentRecord {
	for _, ag := range agents {
		if ag != nil && strings.EqualFold(ag.ID, id) {
			return ag
		}
	}
	return nil
}

// Legacy host directives select group members but use the same dispatch queue,
// cancellation and hop limit as ordinary handoffs.
func relayTargets(th *projection.ThreadView, selfID, text string, peers []*store.AgentRecord) []*store.AgentRecord {
	if th.Kind == "group" && th.GroupMode == "host" && strings.EqualFold(selfID, groupHostID(th)) {
		route := grouprouting.Parse(text)
		if route.End {
			return nil
		}
		if len(route.Speakers) > 0 {
			members := make(map[string]*store.AgentRecord)
			for _, id := range th.GroupMembers {
				if ag := findCallableAgent(peers, id); ag != nil && !strings.EqualFold(id, selfID) {
					members[strings.ToLower(id)] = ag
				}
			}
			var targets []*store.AgentRecord
			for _, speaker := range route.Speakers {
				if ag := members[strings.ToLower(speaker)]; ag != nil {
					targets = append(targets, ag)
				}
			}
			return targets
		}
	}
	if th.Kind == "group" {
		text = grouprouting.StripProtocolTags(text)
	}
	return extractAgentHandoffTargets(text, selfID, peers)
}

func groupHostID(th *projection.ThreadView) string {
	if th.GroupHostID == "" && len(th.GroupMembers) > 0 {
		return th.GroupMembers[0]
	}
	return th.GroupHostID
}

// extractAgentHandoffTargets parses an assistant reply for explicit peer handoffs.
// To prevent accidental triggers from narrative summaries, quotes, or code samples, ONLY
// exact callable peer Agent IDs placed at the start of a non-code, non-blockquote line
// (0–3 leading spaces, ASCII '@' or full-width '＠') are recognized. Multiple consecutive
// leading mentions on the same handoff line (e.g. "@codex @kimi 请分别审查") are supported;
// scanning stops on each line as soon as non-mention prose begins.
func extractAgentHandoffTargets(replyText, selfID string, candidates []*store.AgentRecord) []*store.AgentRecord {
	if len(candidates) == 0 || !strings.ContainsAny(replyText, "@＠") {
		return nil
	}
	peers := make(map[string]*store.AgentRecord)
	for _, ag := range candidates {
		if ag == nil {
			continue
		}
		id := strings.TrimSpace(ag.ID)
		if id != "" && !strings.EqualFold(id, strings.TrimSpace(selfID)) {
			peers[strings.ToLower(id)] = ag
		}
	}
	if len(peers) == 0 {
		return nil
	}

	var out []*store.AgentRecord
	picked := map[string]bool{}

	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	for _, rawLine := range strings.Split(replyText, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)

		if !inFence {
			if ch, n := parseMarkdownFenceOpener(trimmed); n >= 3 {
				inFence = true
				fenceChar = ch
				fenceLen = n
				continue
			}
		} else {
			if isMarkdownFenceCloser(trimmed, fenceChar, fenceLen) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}

		// Only literal spaces (at most three) may precede a handoff.
		unindented := strings.TrimLeft(line, " ")
		if len(line)-len(unindented) > 3 {
			continue
		}
		for _, ag := range handoffLineTargets(unindented, selfID, peers) {
			if !picked[ag.ID] {
				picked[ag.ID] = true
				out = append(out, ag)
			}
		}
	}
	return out
}

// Require both an exact ID and a request on the same line. A bare roster,
// package reference or decorator is not a delegation, while a valid leading
// handoff whose request text itself begins with "@pkg/..." (e.g. "@codex @types/node 报错")
// or lists @self alongside a peer ("@codex @self 请复核") still routes cleanly.
func handoffLineTargets(line, selfID string, peers map[string]*store.AgentRecord) []*store.AgentRecord {
	var targets []*store.AgentRecord
	const separators = " \t,，、:：/"
	selfTrim := strings.TrimSpace(selfID)
	prevSepWasSlash := false
	for strings.HasPrefix(line, "@") || strings.HasPrefix(line, "＠") {
		body, ok := strings.CutPrefix(line, "@")
		if !ok {
			body = strings.TrimPrefix(line, "＠")
		}
		end := strings.IndexAny(body, separators)
		if end <= 0 {
			// A final bare handle (including an unknown one) is not a request.
			return nil
		}
		token := body[:end]
		ag := peers[strings.ToLower(token)]
		if ag == nil {
			if len(targets) == 0 || prevSepWasSlash {
				return nil
			}
			if selfTrim != "" && strings.EqualFold(token, selfTrim) {
				prevSepWasSlash = body[end] == '/'
				line = strings.TrimLeft(body[end:], separators)
				if prevSepWasSlash && !strings.HasPrefix(line, "@") && !strings.HasPrefix(line, "＠") {
					return nil
				}
				continue
			}
			// Non-peer "@..." after an already matched peer (e.g. "@codex @types/node 报错")
			// is part of the request body for the matched target(s).
			break
		}
		targets = append(targets, ag)
		prevSepWasSlash = body[end] == '/'
		line = strings.TrimLeft(body[end:], separators)
		if prevSepWasSlash && !strings.HasPrefix(line, "@") && !strings.HasPrefix(line, "＠") {
			return nil
		}
	}
	if len(targets) == 0 || strings.TrimSpace(line) == "" {
		return nil
	}
	return targets
}

func parseMarkdownFenceOpener(trimmed string) (byte, int) {
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	// CommonMark: backtick fence info strings cannot contain backticks (excludes inline ```code```).
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0
	}
	return ch, n
}

func isMarkdownFenceCloser(trimmed string, fenceChar byte, fenceLen int) bool {
	if len(trimmed) < fenceLen || trimmed[0] != fenceChar {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == fenceChar {
		n++
	}
	return n >= fenceLen && strings.TrimSpace(trimmed[n:]) == ""
}
