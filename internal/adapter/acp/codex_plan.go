package acp

import (
	"encoding/json"
	"strings"
	"sync"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/actor"
)

const (
	planStart      = "<im-xiaoming-plan>"
	planEnd        = "</im-xiaoming-plan>"
	codexPlanGuide = `[Execution plan]
For multi-step work, call update_plan before starting and update it as steps change. Skip simple questions and single edits.
Only if update_plan is unavailable, start each progress update in commentary with the full plan in this format, using the user's language:
` + planStart + `[{"content":"Inspect","status":"in_progress"},{"content":"Verify","status":"pending"}]` + planEnd + `
Use pending, in_progress or completed. Send the last update before your final answer. Keep these tags out of the final answer.`
)

func useCodexPlan(req actor.RunRequest) bool {
	provider := LookupProvider(req.Agent)
	return provider != nil && provider.ID == "codex" && req.IsStandardChat()
}

// Only a marked prefix of Codex commentary can supply a fallback plan. Buffer
// the prefix before privacy unmasking so restored quotes cannot break JSON.
type codexPlanStream struct {
	mu        sync.Mutex
	messageID sdk.MessageId
	pending   string
	prose     bool
	native    bool
}

func (p *codexPlanStream) useNative() {
	p.mu.Lock()
	p.native = true
	p.mu.Unlock()
}

func (p *codexPlanStream) flush() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	tail := p.pending
	p.pending, p.prose, p.messageID = "", false, ""
	return tail
}

func (p *codexPlanStream) consume(chunk *sdk.SessionUpdateAgentMessageChunk) (string, []sdk.PlanEntry) {
	delta := chunk.Content.Text.Text
	codex, _ := chunk.Meta["codex"].(map[string]any)
	if codex["phase"] != "commentary" {
		return p.flush() + delta, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Some ACP versions supply message IDs even without an intervening tool call.
	var tail string
	if id := chunk.MessageId; id != nil && *id != p.messageID {
		tail = p.pending
		p.pending, p.prose, p.messageID = "", false, *id
	}
	text, entries := p.consumePrefix(delta)
	return tail + text, entries
}

func (p *codexPlanStream) consumePrefix(delta string) (string, []sdk.PlanEntry) {
	if p.prose {
		return delta, nil
	}
	text := p.pending + delta
	p.pending = ""
	trimmed := strings.TrimLeft(text, " \r\n\t")
	body, opened := strings.CutPrefix(trimmed, planStart)
	payload, rest, closed := strings.Cut(body, planEnd)
	const maxPlanBytes = 16 * 1024
	if len(text) <= maxPlanBytes && (strings.HasPrefix(planStart, trimmed) || opened && !closed) {
		p.pending = text
		return "", nil
	}
	if opened && closed && len(payload) <= maxPlanBytes {
		if entries := decodeCodexPlan(payload); entries != nil {
			p.prose = strings.TrimSpace(rest) != ""
			if p.native {
				entries = nil
			}
			return rest, entries
		}
	}
	// Never scan later chunks of an ordinary message for examples or lists.
	p.prose = true
	return text, nil
}

func decodeCodexPlan(payload string) []sdk.PlanEntry {
	var entries []sdk.PlanEntry
	if json.Unmarshal([]byte(payload), &entries) != nil || len(entries) == 0 {
		return nil
	}
	for _, entry := range entries {
		if strings.TrimSpace(entry.Content) == "" {
			return nil
		}
		switch entry.Status {
		case sdk.PlanEntryStatusPending, sdk.PlanEntryStatusInProgress, sdk.PlanEntryStatusCompleted:
		default:
			return nil
		}
		switch entry.Priority {
		case "", sdk.PlanEntryPriorityLow, sdk.PlanEntryPriorityMedium, sdk.PlanEntryPriorityHigh:
		default:
			return nil
		}
	}
	return entries
}
