package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/sandbox"
)

type NativeService interface {
	NativeTool(context.Context, actor.RunRequest, string, map[string]string) (any, error)
}

func (a *Adapter) SetNativeBroker(b *native.Broker) { a.nativeBroker = b }
func (a *Adapter) SetNativeService(s NativeService) { a.native = s }
func (a *Adapter) NativeAvailable() bool            { return a.native != nil && a.nativeBroker != nil }

// A broker lookup can race token revocation. Check the token again while
// pinning the session for the entire operation, including writes and events.
func (c *connClient) bindNative(req actor.RunRequest) {
	c.revokeNative()
	if req.Profile != actor.ProfileChat || !c.hostToolsEnabled() || !c.adapter.NativeAvailable() || isProbe(req) {
		return
	}
	c.nativeMu.Lock()
	defer c.nativeMu.Unlock()
	if !c.alive.Load() {
		return
	}
	var token string
	token = c.adapter.nativeBroker.Register(func(ctx context.Context, call native.Call) (string, error) {
		c.callbackMu.RLock()
		defer c.callbackMu.RUnlock()
		c.nativeMu.Lock()
		valid := token != "" && c.nativeToken == token
		c.nativeMu.Unlock()
		if !valid {
			return "", errors.New("expired native session")
		}
		return c.nativeCall(ctx, call)
	})
	c.nativeToken = token
}

func (c *connClient) revokeNative() {
	c.nativeMu.Lock()
	defer c.nativeMu.Unlock()
	if c.nativeToken != "" && c.adapter != nil && c.adapter.nativeBroker != nil {
		c.adapter.nativeBroker.Revoke(c.nativeToken)
		c.nativeToken = ""
	}
}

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
		req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": text}})
		return "Board appended. Do not repeat it.", nil
	}
	if req.Background && tool.Name != "workspace_status" {
		return "", errors.New("unavailable during scheduled execution")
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
		displayCWD := c.cwd
		if c.tc != nil && !c.tc.IsAdmin() && c.tc.ScopedWorkspaceRoot != "" {
			displayCWD = ""
		}
		result = map[string]any{
			"workspaceId":     req.WorkspaceID,
			"cwd":             displayCWD,
			"bwrap":           c.sandboxed,
			"nativeMCP":       true,
			"agentNetwork":    "unknown",
			"approvalProfile": sandbox.Automatic,
			"isolation":       c.adapter.sandbox.Posture(c.tc),
		}
	case "collaboration_peers":
		result = req.PeerGuide
	default:
		result, err = c.adapter.native.NativeTool(ctx, req, tool.Name, args)
	}
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(result)
	if err != nil || len(b) > 256<<10 {
		return "", fmt.Errorf("result too large or invalid")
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
