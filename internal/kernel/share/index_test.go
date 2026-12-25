package share

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestShareIndex_VisibilityAndPermissionResolution(t *testing.T) {
	cs, err := store.NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer cs.Close()

	alice := &store.UserRecord{Username: "alice", PasswordHash: "x", Role: "admin"}
	bob := &store.UserRecord{Username: "bob", PasswordHash: "x", Role: "user"}
	require.NoError(t, cs.CreateUser(alice))
	require.NoError(t, cs.CreateUser(bob))

	// Share workspace with include_existing_threads = false at seq 50.
	_, wsRec, err := cs.UpsertWorkspaceShare(alice.ID, "ws-p1", bob.ID, store.SharePermissionView, false, 50)
	require.NoError(t, err)

	idx, err := NewIndex(cs)
	require.NoError(t, err)

	// Old thread created at seq 20 is NOT visible via workspace share when includeExisting=false.
	perm, src := idx.ThreadPermission(alice.ID, "th-old", "ws-p1", 20, bob.ID)
	require.Empty(t, perm)
	require.Empty(t, src)
	require.False(t, idx.IsThreadActivelyShared(alice.ID, "th-old", "ws-p1", 20))

	// New thread created at seq 55 (> 50) IS visible via workspace share.
	perm, src = idx.ThreadPermission(alice.ID, "th-new", "ws-p1", 55, bob.ID)
	require.Equal(t, store.SharePermissionView, perm)
	require.Equal(t, store.ShareTargetWorkspace, src)
	require.True(t, idx.IsThreadActivelyShared(alice.ID, "th-new", "ws-p1", 55))

	// Explicit collaborate thread share upgrades effective permission to max(view, collaborate).
	_, thRec, err := cs.UpsertThreadShare(alice.ID, "th-new", bob.ID, store.SharePermissionCollaborate)
	require.NoError(t, err)
	idx.UpsertThreadShare(thRec)
	perm, src = idx.ThreadPermission(alice.ID, "th-new", "ws-p1", 55, bob.ID)
	require.Equal(t, store.SharePermissionCollaborate, perm)
	require.Equal(t, store.ShareTargetThread, src)

	// Explicit view thread share on th-old makes th-old visible.
	_, thOldRec, err := cs.UpsertThreadShare(alice.ID, "th-old", bob.ID, store.SharePermissionView)
	require.NoError(t, err)
	idx.UpsertThreadShare(thOldRec)
	perm, src = idx.ThreadPermission(alice.ID, "th-old", "ws-p1", 20, bob.ID)
	require.Equal(t, store.SharePermissionView, perm)
	require.Equal(t, store.ShareTargetThread, src)

	// Toggling workspace include_existing_threads = true + collaborate upgrades th-old too.
	wsRec.IncludeExistingThreads = true
	wsRec.Permission = store.SharePermissionCollaborate
	idx.UpsertWorkspaceShare(wsRec)
	perm, src = idx.ThreadPermission(alice.ID, "th-old", "ws-p1", 20, bob.ID)
	require.Equal(t, store.SharePermissionCollaborate, perm)
	require.Equal(t, store.ShareTargetWorkspace, src)

	// Disabling Bob immediately cuts all permissions.
	idx.SetUserActive(bob.ID, false)
	perm, _ = idx.ThreadPermission(alice.ID, "th-new", "ws-p1", 55, bob.ID)
	require.Empty(t, perm)
	require.Empty(t, idx.WorkspacePermission(alice.ID, "ws-p1", bob.ID))
	require.False(t, idx.IsThreadActivelyShared(alice.ID, "th-new", "ws-p1", 55))
}

func TestCanShareWorkspace_SecurityGuards(t *testing.T) {
	base := t.TempDir()
	adminRoot := filepath.Join(base, "ws", "alice")
	userRoot := filepath.Join(base, "ws", "bob")
	hostProj := filepath.Join(base, "host-project")
	bobSubProj := filepath.Join(userRoot, "my-project")
	require.NoError(t, os.MkdirAll(adminRoot, 0o755))
	require.NoError(t, os.MkdirAll(bobSubProj, 0o755))
	require.NoError(t, os.MkdirAll(hostProj, 0o755))

	adminTC := &tenant.Context{UserID: 1, Username: "alice", Role: tenant.RoleAdmin, WorkspaceRoot: adminRoot}
	userTC := &tenant.Context{UserID: 2, Username: "bob", Role: tenant.RoleUser, WorkspaceRoot: userRoot}

	// ws-default is ALWAYS forbidden even for admin.
	_, ok, _ := CanShareWorkspace(adminTC, &projection.WorkspaceView{ID: "ws-default", Path: adminRoot})
	require.False(t, ok)

	// Sharing own WorkspaceRoot under another ID is also forbidden.
	_, ok, _ = CanShareWorkspace(userTC, &projection.WorkspaceView{ID: "ws-alias", Path: userRoot})
	require.False(t, ok)

	// System roots are forbidden even for admin.
	for _, banned := range []string{"/", "/etc", "/tmp", "/var", "/usr"} {
		_, ok, _ = CanShareWorkspace(adminTC, &projection.WorkspaceView{ID: "ws-sys", Path: banned})
		require.False(t, ok, "must reject system root %s", banned)
	}

	// Host project outside WorkspaceRoot: allowed for admin, forbidden for non-admin.
	safeDir, ok, _ := CanShareWorkspace(adminTC, &projection.WorkspaceView{ID: "ws-host", Path: hostProj})
	require.True(t, ok)
	require.Equal(t, filepath.Clean(hostProj), filepath.Clean(safeDir))

	_, ok, _ = CanShareWorkspace(userTC, &projection.WorkspaceView{ID: "ws-host", Path: hostProj})
	require.False(t, ok, "non-admin must not share host directory outside WorkspaceRoot")

	// Subfolder inside non-admin's WorkspaceRoot is shareable.
	safeDir, ok, _ = CanShareWorkspace(userTC, &projection.WorkspaceView{ID: "ws-sub", Path: bobSubProj})
	require.True(t, ok)
	require.Equal(t, filepath.Clean(bobSubProj), filepath.Clean(safeDir))
}
