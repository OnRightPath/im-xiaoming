package policy_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
)

type stubUsage struct{ c2h, c24h float64 }

func (s stubUsage) UsageWindowUSD(_ int64) (float64, float64) { return s.c2h, s.c24h }

func TestPolicyGate_EnforcesAgentModelAndQuota(t *testing.T) {
	gate := policy.NewGate(stubUsage{c2h: 1.5, c24h: 4.0})
	tc := &tenant.Context{
		UserID:        2,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: t.TempDir(),
		AllowedAgents: []string{"claude"},
		AllowedModels: []string{"claude-sonnet-*"},
		QuotaLimit2h:  2.0,
		QuotaLimitDay: 5.0,
	}

	require.NoError(t, gate.AuthorizeTurn(tc, "claude", "claude-sonnet-4-5"))
	require.ErrorIs(t, gate.AuthorizeTurn(tc, "codex", "claude-sonnet-4-5"), policy.ErrAgentDenied)
	require.ErrorIs(t, gate.AuthorizeTurn(tc, "claude", "claude-opus-4-5"), policy.ErrModelDenied)

	tc.QuotaLimit2h = 1.0
	require.ErrorIs(t, gate.AuthorizeTurn(tc, "claude", "claude-sonnet-4-5"), policy.ErrQuotaExceeded)

	_, _, err := gate.AuthorizeWorkspacePath(tc, tc.WorkspaceRoot, filepath.Join("..", "etc", "passwd"))
	require.ErrorIs(t, err, tenant.ErrPathEscape)
}

func TestPolicyGate_ApprovalReservationFlow(t *testing.T) {
	gate := policy.NewGate(nil)
	ch := gate.RegisterApproval("req-1", 42, "th-1")
	gate.AttachApprovalTurn("req-1", 42, "ws-1", "th-1", "turn-1")

	// Wrong tenant cannot reserve.
	_, ok := gate.ReserveApproval(99, "req-1")
	require.False(t, ok)

	// Exclusive reservation returns authoritative metadata and keeps channel blocked.
	resv, ok := gate.ReserveApproval(42, "req-1")
	require.True(t, ok)
	require.Equal(t, "ws-1", resv.WorkspaceID)
	require.Equal(t, "th-1", resv.ThreadID)
	require.Equal(t, "turn-1", resv.TurnID)
	select {
	case v := <-ch:
		t.Fatalf("channel must stay blocked while reserved, got %q", v)
	default:
	}

	// Concurrent reserve or DecideApproval cannot bypass active reservation.
	_, ok = gate.ReserveApproval(42, "req-1")
	require.False(t, ok)
	require.False(t, gate.DecideApproval(42, "req-1", "allow_once"))

	// Restore on persistence failure keeps channel blocked and makes request retryable.
	gate.RestoreApproval(resv)
	select {
	case v := <-ch:
		t.Fatalf("channel must stay blocked after restore, got %q", v)
	default:
	}

	resv2, ok := gate.ReserveApproval(42, "req-1")
	require.True(t, ok)
	require.True(t, gate.CommitApproval(resv2, "allow_once"))
	require.Equal(t, "allow_once", <-ch)

	// Re-committing or reserving after commit fails cleanly.
	require.False(t, gate.CommitApproval(resv2, "allow_always"))
	_, ok = gate.ReserveApproval(42, "req-1")
	require.False(t, ok)

	// Cancelling thread approvals during an active reservation unblocks with "" and invalidates commit/restore.
	ch2 := gate.RegisterApproval("req-2", 42, "th-2")
	resvCancel, ok := gate.ReserveApproval(42, "req-2")
	require.True(t, ok)
	gate.CancelThreadApprovals(42, "th-2")
	require.Equal(t, "", <-ch2)
	gate.RestoreApproval(resvCancel)
	require.False(t, gate.CommitApproval(resvCancel, "allow_once"))
	_, ok = gate.ReserveApproval(42, "req-2")
	require.False(t, ok)
}
