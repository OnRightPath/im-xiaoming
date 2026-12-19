package acp

import (
	"testing"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/actor"
)

func TestActiveTurnReadsCurrentAutoApprovalSetting(t *testing.T) {
	enabled := false
	turn := &turnTrack{req: actor.RunRequest{CurrentAutoApprove: func() bool { return enabled }}}
	require.False(t, turn.autoApprove())
	enabled = true
	require.True(t, turn.autoApprove())
}
