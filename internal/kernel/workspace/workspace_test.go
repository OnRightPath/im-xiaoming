package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestIsDisallowedSnapshotRoot(t *testing.T) {
	require.True(t, isDisallowedSnapshotRoot("/"))
	require.True(t, isDisallowedSnapshotRoot("/tmp"))

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		require.True(t, isDisallowedSnapshotRoot(home))
	}

	sub := t.TempDir()
	require.False(t, isDisallowedSnapshotRoot(sub))
}

func TestCanAutoInitSnapshotRepo_RespectsContextAndSmallDirs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hi"), 0o644))
	require.True(t, canAutoInitSnapshotRepo(context.Background(), dir))

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, canAutoInitSnapshotRepo(canceled, dir))
}

func TestCaptureSnapshot_CachesIndexAndSkipsDisallowedRoot(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1"), 0o644))

	mgr := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: dir,
		RuntimeRoot:   t.TempDir(),
	}

	s1, err := mgr.CaptureSnapshot(context.Background(), tc, dir, "before")
	require.NoError(t, err)
	require.NotEmpty(t, s1.OID)

	_, err = os.Stat(filepath.Join(dir, ".git", snapshotIndexCacheName))
	require.NoError(t, err, "expected cached snapshot index to be persisted")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2"), 0o644))
	s2, err := mgr.CaptureSnapshot(context.Background(), tc, dir, "after")
	require.NoError(t, err)
	require.NotEmpty(t, s2.OID)
	require.NotEqual(t, s1.OID, s2.OID)

	changed, diff, err := mgr.DiffSnapshots(context.Background(), tc, dir, s1.OID, s2.OID)
	require.NoError(t, err)
	require.Equal(t, []string{"a.txt"}, changed)
	require.Contains(t, diff, "+v2")

	// Disallowed root ($HOME) must be skipped immediately without error.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		tcHome := &tenant.Context{
			UserID:        1,
			Username:      "admin",
			Role:          "admin",
			WorkspaceRoot: home,
			RuntimeRoot:   t.TempDir(),
		}
		res, err := mgr.CaptureSnapshot(context.Background(), tcHome, home, "skip-home")
		require.NoError(t, err)
		require.Empty(t, res.OID)
	}
}

func TestCaptureTreeAndFinalizeTurnSnapshot_SkipsCommitsWhenUnchanged(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644))

	mgr := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: dir,
		RuntimeRoot:   t.TempDir(),
	}

	t1, err := mgr.CaptureTree(context.Background(), tc, dir)
	require.NoError(t, err)
	require.NotEmpty(t, t1.TreeOID)

	// Unchanged working tree -> identical TreeOID, FinalizeTurnSnapshot returns nil with zero snapshot refs.
	t2, err := mgr.CaptureTree(context.Background(), tc, dir)
	require.NoError(t, err)
	require.Equal(t, t1.TreeOID, t2.TreeOID)

	unchangedSnap, err := mgr.FinalizeTurnSnapshot(context.Background(), tc, dir, t1.TreeOID, t2.TreeOID, "b1", "a1")
	require.NoError(t, err)
	require.Nil(t, unchangedSnap)

	// Mutate file -> distinct TreeOID -> FinalizeTurnSnapshot creates commits and lists changed files.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2\n"), 0o644))
	t3, err := mgr.CaptureTree(context.Background(), tc, dir)
	require.NoError(t, err)
	require.NotEqual(t, t1.TreeOID, t3.TreeOID)

	snap, err := mgr.FinalizeTurnSnapshot(context.Background(), tc, dir, t1.TreeOID, t3.TreeOID, "b2", "a2")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, []string{"a.txt"}, snap.ChangedFiles)
	require.NotEmpty(t, snap.BeforeOID)
	require.NotEmpty(t, snap.AfterOID)

	// Verify DiffSnapshots and RestoreSnapshot work seamlessly with finalized OIDs.
	changed, diff, err := mgr.DiffSnapshots(context.Background(), tc, dir, snap.BeforeOID, snap.AfterOID)
	require.NoError(t, err)
	require.Equal(t, []string{"a.txt"}, changed)
	require.Contains(t, diff, "+v2")

	require.NoError(t, mgr.RestoreSnapshot(context.Background(), tc, dir, snap.BeforeOID))
	raw, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	require.NoError(t, err)
	require.Equal(t, "v1\n", string(raw))
}

func TestCaptureAndFinalizeSnapshot_PropagateTreeCommitAndUpdateRefErrors(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644))

	mgr := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: dir,
		RuntimeRoot:   t.TempDir(),
	}

	// Initialize valid baseline repo + tree1.
	t1, err := mgr.CaptureTree(context.Background(), tc, dir)
	require.NoError(t, err)
	require.NotEmpty(t, t1.TreeOID)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2\n"), 0o644))
	t2, err := mgr.CaptureTree(context.Background(), tc, dir)
	require.NoError(t, err)
	require.NotEqual(t, t1.TreeOID, t2.TreeOID)

	for _, failCmd := range []string{"write-tree", "commit-tree", "update-ref"} {
		t.Run("capture fails on "+failCmd, func(t *testing.T) {
			mgr.setGitExecFn(func(ctx context.Context, tc *tenant.Context, d string, extraEnv map[string]string, stdin string, args ...string) (string, error) {
				if len(args) > 0 && args[0] == failCmd {
					return "", errors.New("injected " + failCmd + " failure")
				}
				return mgr.execGit(ctx, tc, d, extraEnv, stdin, args...)
			})
			defer mgr.setGitExecFn(nil)

			res, err := mgr.CaptureSnapshot(context.Background(), tc, dir, "manual")
			require.Error(t, err)
			require.ErrorContains(t, err, "injected "+failCmd+" failure")
			require.Nil(t, res)
		})
	}

	t.Run("finalize fails when update-ref transaction fails", func(t *testing.T) {
		mgr.setGitExecFn(func(ctx context.Context, tc *tenant.Context, d string, extraEnv map[string]string, stdin string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "update-ref" {
				return "", errors.New("injected ref transaction failure")
			}
			return mgr.execGit(ctx, tc, d, extraEnv, stdin, args...)
		})
		defer mgr.setGitExecFn(nil)

		snap, err := mgr.FinalizeTurnSnapshot(context.Background(), tc, dir, t1.TreeOID, t2.TreeOID, "b", "a")
		require.Error(t, err)
		require.ErrorContains(t, err, "injected ref transaction failure")
		require.Nil(t, snap)
	})
}

func TestRestoreSnapshot_AbortsBeforeReadTreeWhenAddFails(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644))

	mgr := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	tc := &tenant.Context{
		UserID:        1,
		Username:      "admin",
		Role:          "admin",
		WorkspaceRoot: dir,
		RuntimeRoot:   t.TempDir(),
	}

	s1, err := mgr.CaptureSnapshot(context.Background(), tc, dir, "v1")
	require.NoError(t, err)
	require.NotEmpty(t, s1.OID)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("new-file\n"), 0o644))

	readTreeCalled := false
	mgr.setGitExecFn(func(ctx context.Context, tc *tenant.Context, d string, extraEnv map[string]string, stdin string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "add" {
			return "", errors.New("injected git add failure")
		}
		if len(args) > 0 && args[0] == "read-tree" {
			readTreeCalled = true
		}
		return mgr.execGit(ctx, tc, d, extraEnv, stdin, args...)
	})
	defer mgr.setGitExecFn(nil)

	err = mgr.RestoreSnapshot(context.Background(), tc, dir, s1.OID)
	require.Error(t, err)
	require.ErrorContains(t, err, "injected git add failure")
	require.False(t, readTreeCalled, "read-tree must not run when git add fails")

	// Working tree must remain untouched.
	raw, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	require.NoError(t, err)
	require.Equal(t, "v2\n", string(raw))
	_, err = os.Stat(filepath.Join(dir, "extra.txt"))
	require.NoError(t, err)
}
