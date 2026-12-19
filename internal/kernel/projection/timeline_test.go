package projection

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotIdentityDisambiguatesSharedStartingCommit(t *testing.T) {
	state := &TenantState{Snapshots: []*SnapshotView{
		{ID: "first", WorkspaceID: "ws", BeforeOID: "common", AfterOID: "one"},
		{ID: "second", WorkspaceID: "ws", BeforeOID: "common", AfterOID: "two"},
		{ID: "other", WorkspaceID: "other", BeforeOID: "common", AfterOID: "three"},
	}}
	require.Nil(t, state.FindSnapshot("ws", "", "common"))
	require.Nil(t, state.FindSnapshot("ws", "other", "common"))
	require.Nil(t, state.FindSnapshot("ws", "first", "different"))
	require.Equal(t, "one", state.FindSnapshot("ws", "first", "common").AfterOID)
	require.Equal(t, "three", state.FindSnapshot("other", "", "common").AfterOID)
}
