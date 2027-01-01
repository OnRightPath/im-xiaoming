package acp

import (
	"context"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestAutomaticChatUsesProviderApprovalOptions(t *testing.T) {
	c := &connClient{agent: &store.AgentRecord{}, turn: &turnTrack{req: actor.RunRequest{Profile: actor.ProfileChat, PermissionProfile: "strict", Background: true}}}
	req := sdk.RequestPermissionRequest{Options: []sdk.PermissionOption{
		{Kind: sdk.PermissionOptionKindRejectOnce, OptionId: "no"},
		{Kind: sdk.PermissionOptionKindAllowAlways, OptionId: "persist"},
	}}
	for _, auto := range []bool{false, true} {
		c.turn.req.AutoApprove = auto
		result, err := c.RequestPermission(context.Background(), req)
		require.NoError(t, err)
		require.NotNil(t, result.Outcome.Cancelled)
	}
	req.Options = append(req.Options, sdk.PermissionOption{Kind: sdk.PermissionOptionKindAllowOnce, OptionId: "once"})
	result, err := c.RequestPermission(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result.Outcome.Selected)
	require.Equal(t, "once", string(result.Outcome.Selected.OptionId))
	c.turn.req.AutoApprove = false
	result, err = c.RequestPermission(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result.Outcome.Cancelled)
}

// Both ordinary chat and agenda have a permission card. The callback must
// wait for a decision when only persistent authority would let it proceed.
func TestPersistentOptionRequiresUserDecision(t *testing.T) {
	for _, background := range []bool{false, true} {
		gate := policy.NewGate(nil)
		req := actor.RunRequest{Profile: actor.ProfileChat, Background: background, AutoApprove: true}
		if background {
			req.Scope.OwnerKind = "agenda"
		}
		c := &connClient{tc: &tenant.Context{UserID: 1}, threadID: "th", adapter: &Adapter{policy: gate}, agent: &store.AgentRecord{}, turn: &turnTrack{req: req}}
		asked := false
		c.turn.req.OnEvent = func(ev actor.StreamEvent) {
			require.Equal(t, "permission_request", ev.Type)
			asked = true
			require.True(t, gate.DecideApproval(1, ev.Data.(map[string]any)["requestId"].(string), "no"))
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		opts := []sdk.PermissionOption{{Kind: sdk.PermissionOptionKindAllowAlways, OptionId: "persist"}, {Kind: sdk.PermissionOptionKindRejectOnce, OptionId: "no"}}
		result, err := c.RequestPermission(ctx, sdk.RequestPermissionRequest{Options: opts})
		cancel()
		require.NoError(t, err)
		require.True(t, asked)
		require.NotNil(t, result.Outcome.Selected)
		require.Equal(t, "no", string(result.Outcome.Selected.OptionId))
	}
}
