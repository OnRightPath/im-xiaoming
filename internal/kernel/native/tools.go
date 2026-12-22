// Package native is the allowlist shared by the stdio bridge and host.
// Identity, workspace, approval decisions and executable commands are never tool arguments.
package native

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type Call struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}
type Handler func(context.Context, Call) (string, error)

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Write       bool           `json:"-"`
}

func tool(name, desc, fields string, write bool) Tool {
	props := map[string]any{}
	required := []string{}
	for _, key := range strings.Fields(fields) {
		if !strings.HasSuffix(key, "?") {
			required = append(required, key)
		}
		props[strings.TrimSuffix(key, "?")] = map[string]string{"type": "string"}
	}
	return Tool{name, desc, map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": required}, write}
}

var Tools = []Tool{
	tool("workspace_context", "Get workspace and Git status, tracked files and recent task facts.", "", false),
	tool("workspace_status", "Current workspace, host sandbox and approval status.", "", false),
	tool("knowledge_list", "Search personal knowledge points by id, name or content in this workspace. Returns revision for writes. Pass next as after for more.", "query? after?", false),
	tool("knowledge_create", "Add a personal knowledge point using the revision from knowledge_list.", "revision name content source?", true),
	tool("knowledge_update", "Patch a listed personal knowledge point at the listed revision.", "revision id name? content? source?", true),
	tool("knowledge_delete", "Withdraw a personal point at the listed revision. Linked notes and relations may become hidden.", "revision id", true),
	tool("knowledge_lookup", "Search public course concepts by ID, name, subject or chapter. An optional one-hop board is reference material. No private learning records or graph writes.", "query", false),
	tool("whiteboard_guide", "Get teaching rules before choosing a whiteboard view. Teach one idea through a worked example. Optional kind: studio (NDJSON), steps, draw, interactive, compare, formula, cause, analogy, instance, quiz, graph.", "kind?", false),
	tool("whiteboard_render", "Display one board in chat. Explain with a worked example using steps, draw or interactive. Use graph as a supplement or for an explicitly requested concept map. Body is JSON text or self-contained interactive HTML. Do not repeat it in prose.", "title kind body", false),
	tool("whiteboard_update", "Append a revised board in chat, keeping earlier versions. Supply the complete replacement.", "title kind body", false),
	tool("agenda_list", "List the user's personal agenda items and reminders. Optional status: all (default), active, done, inbox; optional query matches title, description, or tags.", "status? query?", false),
	tool("agenda_create", "Create an agenda item. Local start/end/due YYYY-MM-DD or YYYY-MM-DDTHH:mm, IANA timezone. reminder=true alerts at start or due. Optional priority 0-3 (or none/low/medium/high), comma-separated tags, parentId, owner (me/shared/assistant), repeat (daily/weekly/monthly/after), every (1-365).", "title timezone start? end? due? reminder? repeat? every? description? priority? tags? parentId? owner?", true),
	tool("agenda_update", "Patch any personal agenda item by version. Same fields as agenda_create. Empty time/tags/parentId clears that field. Preserves existing non-reminder automation actions. Optional operation: complete, reopen, or occurrence ops move/future/done/skip with position.", "itemId version title? timezone? start? end? due? reminder? repeat? every? description? priority? tags? parentId? owner? operation? position?", true),
	tool("agenda_delete", "Delete a personal agenda item by version when it has no non-reminder automation actions.", "itemId version", true),
	tool("schedule_list", "List current workspace agent schedules for this agent.", "", false),
	tool("schedule_create", "Schedule this agent. Use five-field cron and IANA timezone. Future runs do not auto-approve tools.", "name prompt cron timezone", true),
	tool("schedule_update", "Replace (enabled defaults to true) settings for this agent's cron schedule.", "jobId name prompt cron timezone enabled?", true),
	tool("schedule_run", "Run one listed agent schedule now.", "jobId", true),
	tool("schedule_delete", "Delete one listed agent schedule.", "jobId", true),
	tool("scratch_update", "Edit a listed note. Status open, archived or promoted.", "id title? content? status?", true),
	tool("scratch_delete", "Delete a listed note.", "id", true),
	tool("canvas_annotations", "List annotations for a listed artifact.", "artifactId", false),
	tool("canvas_annotation_update", "Edit a listed annotation.", "id note", true),
	tool("canvas_annotation_delete", "Delete a listed annotation.", "id", true),
	tool("scratch_list", "Read this workspace's scratch notes.", "", false),
	tool("scratch_create", "Save a note in this workspace.", "content title?", true),
	tool("canvas_list", "List this workspace's canvas artifacts.", "", false),
	tool("canvas_annotate", "Attach a quoted annotation to a listed artifact.", "artifactId quote note", true),
	tool("memory_recent", "Read recent conversation text in this thread.", "", false),
	tool("collaboration_peers", "List callable peers and handoff syntax for this turn.", "", false),
}

func (c Call) Parse() (Tool, map[string]string, error) {
	for _, t := range Tools {
		if t.Name != c.Name {
			continue
		}
		args := map[string]string{}
		if len(c.Arguments) > 0 {
			if err := json.Unmarshal(c.Arguments, &args); err != nil || args == nil {
				return Tool{}, nil, fmt.Errorf("expected object of strings")
			}
		}
		for key := range args {
			if _, ok := t.InputSchema["properties"].(map[string]any)[key]; !ok {
				return Tool{}, nil, fmt.Errorf("unexpected argument %q", key)
			}
		}
		for _, key := range t.InputSchema["required"].([]string) {
			if strings.TrimSpace(args[key]) == "" {
				return Tool{}, nil, fmt.Errorf("%s required", key)
			}
		}
		return t, args, nil
	}
	return Tool{}, nil, fmt.Errorf("unknown native tool %q", c.Name)
}
