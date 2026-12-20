package acp

import (
	"context"
	sdk "github.com/coder/acp-go-sdk"
	"im-xiaoming/internal/store"
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/actor"
)

func TestAutomaticChatUsesProviderApprovalOptions(t *testing.T) {
	c := &connClient{agent: &store.AgentRecord{}, turn: &turnTrack{req: actor.RunRequest{Profile: actor.ProfileChat, PermissionProfile: "strict", Background: true}}}
	req := sdk.RequestPermissionRequest{Options: []sdk.PermissionOption{
		{Kind: sdk.PermissionOptionKindRejectOnce, OptionId: "no"},
		{Kind: sdk.PermissionOptionKindAllowAlways, OptionId: "persist"},
	}}
	for _, want := range []string{"persist", "once"} {
		result, err := c.RequestPermission(context.Background(), req)
		require.NoError(t, err)
		require.NotNil(t, result.Outcome.Selected)
		require.Equal(t, want, string(result.Outcome.Selected.OptionId))
		req.Options = append(req.Options, sdk.PermissionOption{Kind: sdk.PermissionOptionKindAllowOnce, OptionId: "once"})
	}
}
