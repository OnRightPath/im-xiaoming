package acp

import (
	sdk "github.com/coder/acp-go-sdk"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/sandbox"
)

func (c *connClient) allowOnce(t *turnTrack, req sdk.RequestPermissionRequest) bool {
	if t.req.Profile != actor.ProfileChat {
		return false
	}
	if t.req.Background {
		return t.req.AutoApprove
	}
	profile := t.approvalProfile()
	if profile == sandbox.Automatic {
		return true
	}
	if !c.hostToolsEnabled() || req.ToolCall.Kind == nil {
		return false
	}
	paths := make([]string, 0, len(req.ToolCall.Locations))
	for _, loc := range req.ToolCall.Locations {
		paths = append(paths, loc.Path)
	}
	return sandbox.AllowOnce(profile, string(*req.ToolCall.Kind), c.cwd, paths)
}

func (t *turnTrack) approvalProfile() string {
	if !t.req.Background && t.req.CurrentApproval != nil {
		return t.req.CurrentApproval()
	}
	return sandbox.Profile(t.req.PermissionProfile, t.req.AutoApprove)
}
