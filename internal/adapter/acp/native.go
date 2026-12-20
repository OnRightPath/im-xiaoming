package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/privacyexec"
	"im-xiaoming/internal/kernel/sandbox"
)

type NativeService interface {
	NativeTool(context.Context, actor.RunRequest, string, map[string]string) (any, error)
}

func (a *Adapter) SetNativeService(s NativeService) { a.native = s }
func (a *Adapter) NativeAvailable() bool            { return a.native != nil && a.privacyExec != nil }

func (c *connClient) nativeCall(ctx context.Context, call native.Call) (string, error) {
	tool, args, err := call.Parse()
	if err != nil {
		return "", err
	}
	c.stateMu.RLock()
	t := c.turn
	c.stateMu.RUnlock()
	if t == nil || t.req.Profile != actor.ProfileChat || t.req.OnEvent == nil || !c.hostToolsEnabled() ||
		t.req.Tenant == nil || t.req.Tenant.UserID != c.tc.UserID ||
		t.req.Agent == nil || t.req.Agent.ID != c.agent.ID || t.req.ThreadID != c.threadID {
		return "", errors.New("no active native chat")
	}
	req := t.req
	switch tool.Name {
	case "whiteboard_guide":
		return actor.WhiteboardGuide(args["kind"])
	case "whiteboard_render", "whiteboard_update":
		text, err := actor.BoardText(args["title"], args["kind"], args["body"])
		if err != nil {
			return "", err
		}
		if c.privacyActive {
			text = c.adapter.privacy.UnmaskText(c.tc.UserID, c.threadID, text)
		}
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": text}})
		return "Board appended. Do not repeat it.", nil
	}
	if req.Background && tool.Name != "workspace_status" {
		return "", errors.New("unavailable during scheduled execution")
	}
	if tool.Write && c.privacyActive {
		for _, key := range []string{"name", "prompt", "title", "content", "quote", "note", "source"} {
			if v, ok := args[key]; ok {
				args[key] = c.adapter.privacy.UnmaskText(c.tc.UserID, c.threadID, v)
			}
		}
	}
	if tool.Write {
		if err := c.checkActiveChat(ctx, t); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var result any
	switch tool.Name {
	case "workspace_status":
		result = map[string]any{
			"workspaceId":     req.WorkspaceID,
			"cwd":             c.cwd,
			"bwrap":           c.sandboxed,
			"privacy":         c.privacyActive,
			"privacyFS":       c.privacyMount != nil,
			"nativeMCP":       true,
			"agentNetwork":    "unknown",
			"approvalProfile": sandbox.Automatic,
			"isolation":       c.adapter.sandbox.Posture(c.tc),
			"privacyWarning":  c.privacyWarning,
		}
	case "collaboration_peers":
		result = req.PeerGuide
	default:
		result, err = c.adapter.native.NativeTool(ctx, req, tool.Name, args)
	}
	if err != nil {
		if c.privacyActive {
			return "", errors.New("native request failed; check scope and arguments")
		}
		return "", err
	}
	b, err := json.Marshal(result)
	if err != nil || len(b) > 256<<10 {
		return "", fmt.Errorf("result too large or invalid")
	}
	if c.privacyActive {
		masked, _, err := c.adapter.privacy.MaskText(ctx, c.tc.UserID, c.threadID, string(b))
		if err != nil {
			return "", errors.New("privacy masking failed")
		}
		return masked, nil
	}
	return string(b), nil
}

func (c *connClient) checkActiveChat(ctx context.Context, t *turnTrack) error {
	if t.req.Profile != actor.ProfileChat {
		return errors.New("no active chat")
	}
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if c.turn != t {
		return errors.New("turn ended")
	}
	return ctx.Err()
}

func (c *connClient) approvePrivacyExec(ctx context.Context, _ privacyexec.ExecRequest) error {
	c.stateMu.RLock()
	t := c.turn
	c.stateMu.RUnlock()
	if t == nil || t.req.Profile != actor.ProfileChat || t.req.OnEvent == nil {
		return errors.New("no active chat")
	}
	return c.checkActiveChat(ctx, t)
}
