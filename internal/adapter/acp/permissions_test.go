package acp

import (
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/sandbox"
)

func TestActiveTurnReadsCurrentAutoApprovalSetting(t *testing.T) {
	profile := sandbox.Strict
	turn := &turnTrack{req: actor.RunRequest{CurrentApproval: func() string { return profile }}}
	require.Equal(t, sandbox.Strict, turn.approvalProfile())
	profile = sandbox.Automatic
	require.Equal(t, sandbox.Automatic, turn.approvalProfile())
	// An interactive change cannot grant a scheduled run more authority.
	turn.req.Background = true
	require.Equal(t, sandbox.Strict, turn.approvalProfile())
}
