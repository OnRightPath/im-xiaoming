package projection

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"im-xiaoming/internal/pkg/askquestion"
)

const (
	maxToolActionPaths = 32
	maxToolActionValue = 4096
	maxToolCommand     = 512
	maxToolActionBytes = 1024
)

var patchActionPath = regexp.MustCompile(`(?m)^\*\*\*\s+(?:(?:Update|Add|Delete)\s+File|Move\s+to):\s+(.+?)\s*$`)

func summarizeToolAction(raw any) *ToolActionContext {
	var out ToolActionContext
	used := 0
	keep := func(value string, max int) string {
		remaining := maxToolActionBytes - used
		if remaining <= 0 {
			return ""
		}
		if max > remaining {
			max = remaining
		}
		value = truncateToolContextValue(value, max)
		used += len(value)
		return value
	}
	var visit func(any, string, int)
	addPath := func(path string, write, explicit bool) {
		path = keep(path, maxToolActionValue)
		if path == "" || len(out.Paths) >= maxToolActionPaths {
			return
		}
		out.Paths = append(out.Paths, ToolActionPath{Path: path, Write: write, Explicit: explicit})
	}
	visit = func(value any, key string, depth int) {
		if depth > 8 {
			return
		}
		lower := strings.ToLower(strings.TrimSpace(key))
		switch v := value.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				visit(v[k], k, depth+1)
			}
		case []any:
			if lower == "files" || lower == "paths" || lower == "target_files" {
				for _, item := range v {
					switch x := item.(type) {
					case string:
						addPath(x, lower == "target_files", true)
					case map[string]any:
						visit(x, "", depth+1)
					}
				}
			}
		case string:
			switch {
			case lower == "cwd" || lower == "workdir" || lower == "working_directory" || lower == "directory" || lower == "dir" || lower == "root":
				if out.Workdir == "" && strings.TrimSpace(v) != "" {
					out.Workdir = keep(v, maxToolActionValue)
				}
			case lower == "commandline" || lower == "command" || lower == "cmd" || lower == "script":
				if out.Command == "" && strings.TrimSpace(v) != "" {
					out.Command = keep(v, maxToolCommand)
				}
			case lower == "targetfile" || lower == "target_file" || lower == "destination" || lower == "new_path" || lower == "output_path" || lower == "outputfile":
				addPath(v, true, true)
			case lower == "path" || lower == "file_path" || lower == "filepath" || lower == "absolute_path" || lower == "absolutepath" || lower == "filename" || lower == "file" || lower == "source" || lower == "old_path" || lower == "searchpath" || lower == "directorypath":
				addPath(v, false, true)
			case lower == "patch" || lower == "input" || lower == "diff":
				for _, match := range patchActionPath.FindAllStringSubmatch(v, maxToolActionPaths-len(out.Paths)) {
					if len(match) > 1 {
						addPath(match[1], true, true)
					}
				}
			}
		}
	}
	visit(raw, "", 0)
	if out.Workdir == "" && out.Command == "" && len(out.Paths) == 0 {
		return nil
	}
	return &out
}

func truncateToolContextValue(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

func mergeToolView(dst *ToolView, update ToolEvent) {
	if update.ToolCallID != "" {
		dst.ToolCallID = update.ToolCallID
	}
	if update.Title != "" {
		dst.Title = update.Title
	}
	if update.Kind != "" {
		dst.Kind = update.Kind
	}
	if update.ParentToolCallID != "" {
		dst.ParentToolCallID = update.ParentToolCallID
	}
	if update.Status != "" {
		dst.Status = update.Status
	}
	if update.ActionContext != nil {
		dst.ActionContext = cloneToolActionContext(update.ActionContext)
	} else if update.RawInput != nil {
		dst.ActionContext = summarizeToolAction(update.RawInput)
	}
	dst.HasDetails = dst.HasDetails || update.HasDetails || update.RawInput != nil || update.RawOutput != nil
}

func mergeToolDetail(dst *ToolDetail, update ToolEvent) {
	mergeToolView(&dst.ToolView, update)
	if update.RawInput != nil {
		dst.RawInput = update.RawInput
	}
	if update.RawOutput != nil {
		dst.RawOutput = update.RawOutput
	}
}

func cloneToolActionContext(src *ToolActionContext) *ToolActionContext {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Paths = slices.Clone(src.Paths)
	return &cp
}

// ToolEventFromView forks only the compact information already retained by the projection.
func ToolEventFromView(view ToolView) ToolEvent {
	return ToolEvent{
		ToolCallID: view.ToolCallID, ParentToolCallID: view.ParentToolCallID,
		Title: view.Title, Kind: view.Kind, Status: view.Status,
		ActionContext: cloneToolActionContext(view.ActionContext), HasDetails: view.HasDetails,
	}
}

// MergeToolDetails rebuilds one tool call from its ordered journal payloads.
func MergeToolDetails(payloads []json.RawMessage, toolCallID string) (*ToolDetail, bool) {
	var merged ToolDetail
	found := false
	for _, payload := range payloads {
		var update ToolEvent
		if err := json.Unmarshal(payload, &update); err != nil || update.ToolCallID != toolCallID {
			continue
		}
		mergeToolDetail(&merged, update)
		found = true
	}
	if !found {
		return nil, false
	}
	return &merged, true
}

// SlimToolEvent bounds live event payloads while preserving small ask-question
// inputs needed to render the approval companion immediately.
func SlimToolEvent(event ToolEvent) ToolEvent {
	isAsk := askquestion.IsToolName(event.Title, event.Kind)
	hasDetails := event.HasDetails || event.RawInput != nil || event.RawOutput != nil
	if event.ActionContext == nil && event.RawInput != nil {
		event.ActionContext = summarizeToolAction(event.RawInput)
	}
	if isAsk {
		event.RawOutput = nil
	} else {
		event.RawInput = nil
		event.RawOutput = nil
	}
	var truncated bool
	event.Title, truncated = compactToolTitle(event.Title)
	event.HasDetails = hasDetails || truncated
	return event
}

func compactToolTitle(title string) (string, bool) {
	var b strings.Builder
	b.Grow(min(len(title), maxSlimToolTitleRunes+3))
	spaces, count := false, 0
	for _, r := range title {
		if unicode.IsSpace(r) {
			spaces = b.Len() > 0
			continue
		}
		if spaces {
			if count == maxSlimToolTitleRunes {
				b.WriteRune('…')
				return b.String(), true
			}
			b.WriteByte(' ')
			count++
			spaces = false
		}
		if count == maxSlimToolTitleRunes {
			b.WriteRune('…')
			return b.String(), true
		}
		b.WriteRune(r)
		count++
	}
	return b.String(), false
}
