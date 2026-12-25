package acp

import (
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestACP_NoHostToolsForBtwAndSummaryProfiles(t *testing.T) {
	require.True(t, isNoHostToolsProfile(actor.ProfileTitle))
	require.True(t, isNoHostToolsProfile(actor.ProfileBtw))
	require.True(t, isNoHostToolsProfile(actor.ProfileSummary))
	require.False(t, isNoHostToolsProfile(actor.ProfileChat))
	require.False(t, isNoHostToolsProfile(actor.ProfileLearn))

	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	require.NoError(t, os.MkdirAll(ws, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello"), 0o644))

	broker, err := native.NewBroker(filepath.Join(tmp, "native.sock"))
	require.NoError(t, err)
	defer broker.Close()

	tc := &tenant.Context{
		UserID:        2,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: ws,
		SkillsRoot:    filepath.Join(tmp, "skills"),
		RuntimeRoot:   filepath.Join(tmp, "rt"),
	}
	c := &connClient{
		tc:          tc,
		cwd:         ws,
		agent:       &store.AgentRecord{ID: "studio", Name: "Studio"},
		adapter:     &Adapter{policy: policy.NewGate(nil), nativeBroker: broker},
		nativeToken: "tok",
		noHostTools: true,
	}

	require.Empty(t, c.sessionMCPServers())

	_, err = c.ReadTextFile(t.Context(), sdk.ReadTextFileRequest{Path: filepath.Join(ws, "a.txt")})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	_, err = c.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{Path: filepath.Join(ws, "b.txt"), Content: "x"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	_, err = c.CreateTerminal(t.Context(), sdk.CreateTerminalRequest{Command: "/bin/sh"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "disabled")

	permResp, err := c.RequestPermission(t.Context(), sdk.RequestPermissionRequest{
		Options: []sdk.PermissionOption{{OptionId: "allow_once", Kind: sdk.PermissionOptionKindAllowOnce}},
	})
	require.NoError(t, err)
	require.NotNil(t, permResp.Outcome.Cancelled)
	require.Nil(t, permResp.Outcome.Selected)
}

func TestACP_ScopedReadOnlyBlocksWriteAndEnforcesWorkspacePinning(t *testing.T) {
	tmp := t.TempDir()
	sharedDir := filepath.Join(tmp, "alice-ws", "shared")
	privateDir := filepath.Join(tmp, "alice-ws", "private")
	bobWS := filepath.Join(tmp, "bob-ws")
	require.NoError(t, os.MkdirAll(sharedDir, 0o755))
	require.NoError(t, os.MkdirAll(privateDir, 0o755))
	require.NoError(t, os.MkdirAll(bobWS, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sharedDir, "ok.txt"), []byte("shared-data"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(privateDir, "secret.txt"), []byte("top-secret"), 0o644))

	bobTC := &tenant.Context{
		UserID:        2,
		Username:      "bob",
		Role:          tenant.RoleUser,
		WorkspaceRoot: bobWS,
		SkillsRoot:    filepath.Join(tmp, "bob-skills"),
		RuntimeRoot:   filepath.Join(tmp, "bob-rt"),
	}
	roTC := bobTC.WithSharedWorkspace(sharedDir, true)
	c := &connClient{
		tc:          roTC,
		ownerUserID: 1,
		cwd:         sharedDir,
		agent:       &store.AgentRecord{ID: "studio", Name: "Studio"},
		adapter:     &Adapter{policy: policy.NewGate(nil)},
	}

	// Reading inside ScopedWorkspaceRoot succeeds.
	readResp, err := c.ReadTextFile(t.Context(), sdk.ReadTextFileRequest{Path: "ok.txt"})
	require.NoError(t, err)
	require.Equal(t, "shared-data", readResp.Content)

	// Reading outside ScopedWorkspaceRoot (owner's sibling private dir or bob's own dir) is rejected.
	_, err = c.ReadTextFile(t.Context(), sdk.ReadTextFileRequest{Path: filepath.Join(privateDir, "secret.txt")})
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// Writing inside ScopedWorkspaceReadOnly is rejected with ErrForbidden.
	_, err = c.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{Path: "new.txt", Content: "hack"})
	require.ErrorIs(t, err, tenant.ErrForbidden)

	// Writable scoped workspace permits writing inside ScopedWorkspaceRoot only.
	c.tc = bobTC.WithSharedWorkspace(sharedDir, false)
	_, err = c.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{Path: "collab.txt", Content: "ok"})
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(sharedDir, "collab.txt"))
	require.NoError(t, err)
	require.Equal(t, "ok", string(raw))
	_, err = c.WriteTextFile(t.Context(), sdk.WriteTextFileRequest{Path: filepath.Join(privateDir, "escape.txt"), Content: "no"})
	require.ErrorIs(t, err, tenant.ErrPathEscape)

	// Launch keys & configs strictly segregate owner vs collaborator and ro vs rw.
	adapter := &Adapter{policy: policy.NewGate(nil), agentEpoch: map[string]uint64{}, authEpoch: map[string]uint64{}, authChanging: map[string]bool{}}
	ag := &store.AgentRecord{ID: "studio", Command: "/bin/echo"}
	aliceTC := &tenant.Context{UserID: 1, Username: "alice", Role: tenant.RoleAdmin, WorkspaceRoot: filepath.Join(tmp, "alice-ws")}
	lAlice, err := adapter.prepareLaunch(t.Context(), actor.RunRequest{Tenant: aliceTC, OwnerUserID: 1, ThreadID: "th-1", Agent: ag, CWD: sharedDir})
	require.NoError(t, err)
	lBobRO, err := adapter.prepareLaunch(t.Context(), actor.RunRequest{Tenant: roTC, OwnerUserID: 1, ThreadID: "th-1", Agent: ag, CWD: sharedDir})
	require.NoError(t, err)
	lBobRW, err := adapter.prepareLaunch(t.Context(), actor.RunRequest{Tenant: bobTC.WithSharedWorkspace(sharedDir, false), OwnerUserID: 1, ThreadID: "th-1", Agent: ag, CWD: sharedDir})
	require.NoError(t, err)

	require.NotEqual(t, lAlice.key, lBobRO.key)
	require.Equal(t, int64(1), lBobRO.key.ownerUserID)
	require.Equal(t, int64(0), lAlice.key.ownerUserID)
	require.NotEqual(t, lBobRO.config, lBobRW.config)
	require.NotEqual(t, lAlice.config, lBobRW.config)
}

func TestACP_CancelSharedThreadEvictsIdleCollaboratorWithoutCancellingOwnerApproval(t *testing.T) {
	gate := policy.NewGate(nil)
	a := &Adapter{
		policy: gate,
		conns:  make(map[poolKey]*connClient),
	}
	bobKey := poolKey{userID: 2, ownerUserID: 1, threadID: "th-1", agentID: "studio"}
	aliceKey := poolKey{userID: 1, ownerUserID: 0, threadID: "th-1", agentID: "studio"}
	bobConn := &connClient{ownerUserID: 1, threadID: "th-1"} // idle (inFlight == 0)
	aliceConn := &connClient{ownerUserID: 1, threadID: "th-1"}
	a.conns[bobKey] = bobConn
	a.conns[aliceKey] = aliceConn

	ownerApprovalCh := gate.RegisterApproval("owner-req", 1, "th-1")
	defer gate.UnregisterApproval("owner-req")

	// Revoking Bob's access on th-1 MUST immediately evict Bob's idle pooled conn,
	// leave Alice's conn intact, AND leave Alice's pending approval untouched!
	a.CancelSharedThread(1, 2, "th-1", "")

	a.mu.Lock()
	_, bobStillPooled := a.conns[bobKey]
	_, aliceStillPooled := a.conns[aliceKey]
	a.mu.Unlock()
	require.False(t, bobStillPooled, "idle collaborator ACP conn must be evicted immediately on revocation")
	require.True(t, aliceStillPooled, "owner ACP conn must not be evicted when revoking collaborator")

	select {
	case v := <-ownerApprovalCh:
		t.Fatalf("owner pending approval must NOT be cancelled when evicting idle collaborator (got %q)", v)
	default:
	}
}
