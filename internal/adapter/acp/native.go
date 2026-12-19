package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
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
		for _, key := range []string{"name", "prompt", "title", "content", "quote", "note"} {
			if v, ok := args[key]; ok {
				args[key] = c.adapter.privacy.UnmaskText(c.tc.UserID, c.threadID, v)
			}
		}
	}
	if tool.Write {
		if err := c.approveNative(ctx, t, call); err != nil {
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
			"approvalProfile": t.approvalProfile(),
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

func (c *connClient) approveNative(ctx context.Context, t *turnTrack, call native.Call) error {
	if t.req.Profile == actor.ProfileChat && !t.req.Background && t.approvalProfile() == sandbox.Automatic {
		c.stateMu.RLock()
		defer c.stateMu.RUnlock()
		if c.turn != t {
			return errors.New("turn ended")
		}
		return ctx.Err()
	}
	gate := c.adapter.policy
	if gate == nil {
		return errors.New("approval unavailable")
	}
	id := uuid.NewString()
	ch := gate.RegisterApproval(id, c.tc.UserID, c.threadID)
	defer gate.UnregisterApproval(id)
	t.req.OnEvent(actor.StreamEvent{Type: "permission_request", Data: map[string]any{"requestId": id, "toolCallId": id, "title": "小明 · " + call.Name, "rawInput": call.Arguments, "options": []map[string]any{
		{"optionId": "allow_once", "name": "允许本次", "kind": "allow_once"}, {"optionId": "reject_once", "name": "拒绝", "kind": "reject_once"},
	}}})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return errors.New("turn ended")
	case decision := <-ch:
		c.stateMu.RLock()
		active := c.turn == t
		c.stateMu.RUnlock()
		if !active || decision != "allow_once" {
			return errors.New("native action denied")
		}
		return nil
	}
}

// privacy_exec can run arbitrary shell code. File approval profiles never authorize it.
func (c *connClient) approvePrivacyExec(ctx context.Context, req privacyexec.ExecRequest) error {
	c.stateMu.RLock()
	t := c.turn
	c.stateMu.RUnlock()
	if t == nil || t.req.Profile != actor.ProfileChat || t.req.OnEvent == nil {
		return errors.New("no active chat")
	}
	if t.req.Background {
		if t.req.AutoApprove {
			return nil
		}
		return errors.New("scheduled command not authorized")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.approveNative(ctx, t, native.Call{Name: "privacy_exec", Arguments: raw})
}
