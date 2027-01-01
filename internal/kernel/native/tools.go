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
	tool("whiteboard_guide", "Get teaching rules before choosing a whiteboard view. Teach one idea through a worked example. Optional kind: studio (NDJSON), steps, draw, interactive, compare, formula, cause, analogy, instance.", "kind?", false),
	tool("whiteboard_render", "Display one board in chat. Explain with a worked example using steps, draw or interactive. Body is JSON text or self-contained interactive HTML. Do not repeat it in prose.", "title kind body", false),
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
	tool("scratch_update", "Edit a listed note. Status open, archived or promoted.", "id version title? content? status?", true),
	tool("scratch_delete", "Delete a listed note using its current version.", "id version", true),
	tool("canvas_annotations", "List annotations for a listed artifact.", "artifactId", false),
	tool("canvas_annotation_update", "Edit a listed annotation.", "id note", true),
	tool("canvas_annotation_delete", "Delete a listed annotation.", "id", true),
	tool("scratch_list", "Read this workspace's scratch notes.", "", false),
	tool("scratch_create", "Save a note in this workspace.", "content title?", true),
	tool("canvas_list", "List this workspace's canvas artifacts.", "", false),
	tool("canvas_annotate", "Attach a quoted annotation to a listed artifact.", "artifactId quote note", true),
	tool("memory_recent", "Read recent conversation text in this thread.", "", false),
	tool("collaboration_peers", "List callable peers and handoff syntax for this turn.", "", false),
	tool("remote_nodes", "List the administrator's paired remote computers. Always call this first and use an exact listed nodeId. Online state, platform, user and local confirmation mode are returned.", "", false),
	tool("remote_exec", "Run a shell command on a listed remote computer. The local user may need to approve it. wait is 0-60 seconds (default 15); timeout is the total task limit up to 86400. If still running, poll the returned taskId with remote_task.", "nodeId command cwd? wait? timeout?", true),
	tool("remote_task", "Read, wait for, or terminate a remote command task. action is status (default), wait, or kill; wait is 0-60 seconds. Use a taskId returned by remote_exec.", "nodeId taskId action? wait?", true),
	tool("remote_read", "Read at most 64 KiB from a regular file on a listed remote computer. The local user may need to approve it. Binary content is base64 encoded.", "nodeId path", false),
	tool("remote_write", "Write at most 64 KiB of text to a file on a listed remote computer. The local user may need to approve it. Overwrites atomically by default; append=true appends. Pass content as an empty string to create an empty file.", "nodeId path content? append?", true),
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
