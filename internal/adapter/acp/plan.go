package acp

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/actor"
)

func (c *connClient) emitPlanEntries(t *turnTrack, entries []sdk.PlanEntry) {
	if t == nil {
		return
	}
	if t.codexPlan != nil {
		t.codexPlan.useNative()
	}
	c.publishPlan(t, entries)
}

func (c *connClient) publishPlan(t *turnTrack, entries []sdk.PlanEntry) {
	// Some agents replay identical tool inputs when the tool finishes.
	t.mu.Lock()
	if t.lastPlan != nil && slices.EqualFunc(t.lastPlan, entries, func(a, b sdk.PlanEntry) bool {
		return a.Content == b.Content && a.Status == b.Status && a.Priority == b.Priority
	}) {
		t.mu.Unlock()
		return
	}
	t.lastPlan = append([]sdk.PlanEntry{}, entries...)
	t.mu.Unlock()

	data := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		content := entry.Content
		if c.privacyActive && c.adapter != nil && c.adapter.privacy != nil {
			content = c.adapter.privacy.UnmaskText(c.tc.UserID, c.threadID, content)
		}
		data = append(data, map[string]any{
			"content": content, "priority": string(entry.Priority), "status": string(entry.Status),
		})
	}
	if t.req.OnEvent != nil {
		t.req.OnEvent(actor.StreamEvent{Type: "plan", Data: data})
	}
}

func (c *connClient) emitToolPlan(t *turnTrack, id, title string, raw any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if isPlanToolName(title) {
		if id != "" {
			if t.planToolCalls == nil {
				t.planToolCalls = map[string]string{}
			}
			t.planToolCalls[id] = title
		}
	} else if id != "" {
		title = t.planToolCalls[id]
	}
	t.mu.Unlock()
	if raw == nil || !isPlanToolName(title) {
		return
	}
	if entries, ok := planEntriesFromTool(title, raw); ok {
		c.emitPlanEntries(t, entries)
	}
}

func isPlanToolName(title string) bool {
	switch canonicalPlanKey(title) {
	case "updateplan", "runupdateplan", "updatesteps", "runupdatesteps", "planupdate", "todowrite", "runtodowrite", "taskplan", "exitplanmode", "presentplan":
		return true
	}
	return false
}

func planEntriesFromTool(title string, raw any) ([]sdk.PlanEntry, bool) {
	if !isPlanToolName(title) {
		return nil, false
	}
	raw = decodePlanJSON(raw)
	if text, ok := raw.(string); ok {
		return markdownPlanEntries(text), true
	}
	return planEntriesFromValue(raw, 0)
}

func planEntriesFromValue(value any, depth int) ([]sdk.PlanEntry, bool) {
	if depth > 3 {
		return nil, false
	}
	switch v := value.(type) {
	case []any:
		return planEntriesFromArray(v), true
	case map[string]any:
		for _, key := range []string{"plan", "todos", "steps", "tasks", "entries", "items"} {
			if nested, ok := lookupPlanValue(v, key); ok {
				nested = decodePlanJSON(nested)
				if text, ok := nested.(string); ok {
					return markdownPlanEntries(text), true
				}
				if entries, ok := planEntriesFromValue(nested, depth+1); ok {
					return entries, true
				}
			}
		}
		for _, key := range []string{"input", "params", "parameters", "arguments", "args", "data"} {
			if nested, ok := lookupPlanValue(v, key); ok {
				if entries, ok := planEntriesFromValue(decodePlanJSON(nested), depth+1); ok {
					return entries, true
				}
			}
		}
	}
	return nil, false
}

func planEntriesFromArray(items []any) []sdk.PlanEntry {
	entries := make([]sdk.PlanEntry, 0, len(items))
	for _, item := range items {
		switch v := item.(type) {
		case string:
			if content := strings.TrimSpace(v); content != "" {
				entries = append(entries, sdk.PlanEntry{Content: content, Status: sdk.PlanEntryStatusPending})
			}
		case map[string]any:
			content := firstPlanString(v, "content", "step", "description", "title", "task", "text", "name", "activeForm")
			if content == "" {
				continue
			}
			status := normalizePlanStatus(firstPlanString(v, "status", "state"))
			entries = append(entries, sdk.PlanEntry{
				Content:  content,
				Priority: sdk.PlanEntryPriority(firstPlanString(v, "priority")),
				Status:   status,
			})
		}
	}
	return entries
}

func markdownPlanEntries(markdown string) []sdk.PlanEntry {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	entries := make([]sdk.PlanEntry, 0)
	inFence := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" {
			continue
		}
		status := sdk.PlanEntryStatusPending
		content := ""
		for _, prefix := range []string{"-", "*", "+"} {
			if !strings.HasPrefix(trimmed, prefix+" ") {
				continue
			}
			content = strings.TrimSpace(strings.TrimPrefix(trimmed, prefix+" "))
			if len(content) >= 3 && content[0] == '[' && content[2] == ']' {
				switch content[1] {
				case 'x', 'X':
					status = sdk.PlanEntryStatusCompleted
				case '-', '~', '>':
					status = sdk.PlanEntryStatusInProgress
				}
				content = strings.TrimSpace(content[3:])
			}
			break
		}
		if content == "" {
			content = numberedPlanContent(trimmed)
		}
		if content != "" {
			entries = append(entries, sdk.PlanEntry{Content: content, Status: status})
		}
	}
	if len(entries) > 0 {
		return entries
	}

	paragraph := []string{}
	flush := func() {
		if len(paragraph) == 0 {
			return
		}
		content := strings.TrimSpace(strings.Join(paragraph, " "))
		if content != "" {
			entries = append(entries, sdk.PlanEntry{Content: content, Status: sdk.PlanEntryStatusPending})
		}
		paragraph = paragraph[:0]
	}
	inFence = false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			flush()
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if trimmed == "" {
			flush()
			continue
		}
		for strings.HasPrefix(trimmed, "#") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
		}
		if trimmed != "" && !isPlanRule(trimmed) {
			paragraph = append(paragraph, trimmed)
		}
	}
	flush()
	return entries
}

func numberedPlanContent(line string) string {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(line) || (line[i] != '.' && line[i] != ')') || line[i+1] != ' ' {
		return ""
	}
	return strings.TrimSpace(line[i+2:])
}

func isPlanRule(line string) bool {
	if len(line) < 3 {
		return false
	}
	for _, r := range line {
		if r != '-' && r != '*' && r != '_' && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func normalizePlanStatus(status string) sdk.PlanEntryStatus {
	switch canonicalPlanKey(status) {
	case "completed", "complete", "done", "closed":
		return sdk.PlanEntryStatusCompleted
	case "inprogress", "active", "running", "doing", "current", "started":
		return sdk.PlanEntryStatusInProgress
	default:
		return sdk.PlanEntryStatusPending
	}
}

func decodePlanJSON(value any) any {
	var raw []byte
	switch v := value.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			return v
		}
		raw = []byte(trimmed)
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	default:
		return value
	}
	var decoded any
	if json.Unmarshal(raw, &decoded) == nil {
		return decoded
	}
	return value
}

func lookupPlanValue(values map[string]any, name string) (any, bool) {
	for key, value := range values {
		if canonicalPlanKey(key) == canonicalPlanKey(name) {
			return value, true
		}
	}
	return nil, false
}

func firstPlanString(values map[string]any, names ...string) string {
	for _, name := range names {
		value, ok := lookupPlanValue(values, name)
		if !ok {
			continue
		}
		switch v := value.(type) {
		case string:
			if text := strings.TrimSpace(v); text != "" {
				return text
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

func canonicalPlanKey(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, strings.TrimSpace(value))
}
