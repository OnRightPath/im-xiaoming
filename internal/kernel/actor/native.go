package actor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"im-xiaoming/internal/kernel/projection"
)

// WhiteboardGuide returns teaching instructions only when the agent requests them.
func WhiteboardGuide(kind string) (string, error) {
	if kind == "studio" {
		return whiteboardTeaching + "\n" + studioGuide, nil
	}
	if kind == "" {
		return inlineWhiteboardGuide, nil
	}
	var spec string
	section := func(start, end string) string {
		_, tail, _ := strings.Cut(inlineWhiteboardGuide, start)
		body, _, _ := strings.Cut(tail, end)
		return start + body
	}
	switch kind {
	case "interactive":
		spec = section("1. **交互实验", "2. **边讲边画")
	case "steps":
		spec = section("2. **边讲边画", "3. **单张")
	case "draw":
		spec = section("3. **单张", "4. **结构化")
	case "compare", "formula", "cause", "analogy", "instance":
		for _, line := range strings.Split(inlineWhiteboardGuide, "\n") {
			if strings.Contains(line, `"kind":"`+kind+`"`) {
				spec = line
				break
			}
		}
	}
	if spec == "" {
		return "", fmt.Errorf("unsupported whiteboard kind")
	}
	if kind == "steps" || kind == "draw" {
		_, palette, _ := strings.Cut(inlineWhiteboardGuide, "## SVG")
		spec += "\n## SVG" + palette
	}
	return whiteboardTeaching + "\n" + spec + "\n调用 whiteboard_render 时 body 仅传内部 JSON 文本或交互 HTML，省略外层白板标签。", nil
}

func BoardText(title, kind, body string) (string, error) {
	if kind == "" || kind == "studio" || strings.ContainsAny(title, "\r\n<>\"") || len(title) > 512 || len(body) > 256<<10 || strings.Contains(strings.ToLower(body), "im-xiaoming-whiteboard") {
		return "", fmt.Errorf("invalid whiteboard title or body")
	}
	if _, err := WhiteboardGuide(kind); err != nil {
		return "", err
	}
	attr := ""
	if kind == "interactive" {
		attr = `kind="interactive" `
	} else {
		var doc struct {
			Kind string
			SVG  string
		}
		if json.Unmarshal([]byte(body), &doc) != nil || doc.Kind != kind || ((kind == "draw" || kind == "steps") && (len(doc.SVG) == 0 || len(doc.SVG) > 14<<10)) {
			return "", fmt.Errorf("invalid board JSON, kind or SVG size")
		}
	}
	return "\n\n<im-xiaoming-whiteboard " + attr + "title=\"" + title + "\">\n" + body + "\n</im-xiaoming-whiteboard>\n\n", nil
}

// NativeContext reuses the same delivery and group-recipient filters as a fresh session.
func (r *Runtime) NativeContext(ctx context.Context, req RunRequest, th *projection.ThreadView, st *projection.TenantState, workspace bool) (string, error) {
	page := st.ThreadSnapshot(th.ID)
	turns := nativeHistory(page.Turns)
	ownerID := req.OwnerUserID
	if ownerID == 0 {
		ownerID = req.Tenant.UserID
	}
	crossTenant := ownerID != req.Tenant.UserID
	root := ""
	if strings.TrimSpace(req.Tenant.ScopedWorkspaceRoot) != "" {
		root = req.Tenant.ScopedWorkspaceRoot
	} else if !req.Tenant.IsAdmin() {
		root = req.Tenant.WorkspaceRoot
	}
	var ws workspacePathIndex
	if crossTenant {
		if req.SharedWorkspaceWritable || strings.TrimSpace(req.CWD) != "" {
			ws = workspacePathIndex{currentWSID: th.WorkspaceID, currentCWD: req.CWD}
		}
	} else {
		ws = r.buildWorkspacePathIndex(ownerID, th, req.CWD)
	}
	if workspace {
		info := r.buildWorkspaceContextInfoForOwner(ctx, ownerID, req.Tenant, th, req.CWD, crossTenant)
		return formatWorkspaceAnchor(info, extractThreadFactsInContext(turns, ws, root, !crossTenant)), nil
	}
	h := promptHistory{page: page, crossTenant: crossTenant, ws: ws, root: root, recipient: turnRecipient{groupThread: th.Kind == "group", recipientID: req.Agent.ID, recipientName: req.Agent.Name}}
	return h.format(ctx, turns[max(0, len(turns)-10):], 12000)
}
