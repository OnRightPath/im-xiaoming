package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func changeFixture(t *testing.T) (*Manager, *tenant.Context, string) {
	t.Helper()
	root := t.TempDir()
	manager := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	user := &tenant.Context{UserID: 1, Username: "alice", DisplayName: "Alice", Role: tenant.RoleAdmin, WorkspaceRoot: root, RuntimeRoot: t.TempDir()}
	require.NoError(t, manager.InitGit(t.Context(), user, root))
	return manager, user, root
}

func TestSaveUsesBaseVersionAndPreservesPermissions(t *testing.T) {
	manager, user, root := changeFixture(t)
	path := filepath.Join(root, "run")
	require.NoError(t, os.WriteFile(path, []byte("one"), 0o755))
	// Set the initial mode explicitly even under the release script’s restrictive umask.
	require.NoError(t, os.Chmod(path, 0o755))
	require.NoError(t, manager.WriteFile(user, root, "run", "two", tenant.FileVersion([]byte("one"))))
	for _, version := range []string{"", tenant.FileVersion([]byte("one"))} {
		require.ErrorIs(t, manager.WriteFile(user, root, "run", "stale", version), tenant.ErrFileChanged)
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "two", string(raw))
	require.NoError(t, os.Remove(path))
	require.ErrorIs(t, manager.WriteFile(user, root, "run", "stale", tenant.FileVersion(raw)), tenant.ErrFileChanged)
	require.NoError(t, manager.WriteFile(user, root, "run", "new", ""))
}

func TestUndoOnlyReviewedChanges(t *testing.T) {
	for _, conflict := range []string{"", "edited", "deleted", "recreated", "newly edited"} {
		t.Run(conflict, func(t *testing.T) {
			manager, user, root := changeFixture(t)
			write := func(name, content string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o644))
			}
			read := func(name string) string {
				raw, err := os.ReadFile(filepath.Join(root, name))
				require.NoError(t, err)
				return string(raw)
			}
			write("a", "old\n")
			write("b", "untouched")
			write("removed", "previous")
			before, err := manager.CaptureSnapshot(t.Context(), user, root, "before")
			require.NoError(t, err)
			write("a", "agent\n")
			require.NoError(t, os.Remove(filepath.Join(root, "removed")))
			write("generated", "new")
			after, err := manager.CaptureSnapshot(t.Context(), user, root, "after")
			require.NoError(t, err)
			write("b", "manual")
			write("c", "unrelated")
			switch conflict {
			case "edited":
				write("a", "manual")
			case "deleted":
				require.NoError(t, os.Remove(filepath.Join(root, "a")))
			case "recreated":
				write("removed", "different")
			case "newly edited":
				write("generated", "manual")
			}
			err = manager.UndoChanges(t.Context(), user, root, before.OID, after.OID)
			require.Equal(t, "manual", read("b"))
			require.Equal(t, "unrelated", read("c"))
			if conflict != "" {
				require.ErrorIs(t, err, tenant.ErrFileChanged)
				if conflict == "deleted" {
					require.NoFileExists(t, filepath.Join(root, "a"))
				}
				if conflict == "edited" {
					require.Equal(t, "manual", read("a"))
				}
				if conflict == "recreated" {
					require.Equal(t, "different", read("removed"))
				}
				if conflict == "newly edited" {
					require.Equal(t, "manual", read("generated"))
				} else {
					require.Equal(t, "new", read("generated"))
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, "old\n", read("a"))
			require.Equal(t, "previous", read("removed"))
			require.NoFileExists(t, filepath.Join(root, "generated"))
		})
	}
}

func TestSnapshotAndPreviewKeepExactPaths(t *testing.T) {
	manager, user, root := changeFixture(t)
	before, err := manager.CaptureTree(t.Context(), user, root)
	require.NoError(t, err)
	names := []string{" 中文草稿 ", "line\nbreak"}
	for _, name := range names {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("text"), 0o644))
	}
	after, err := manager.CaptureTree(t.Context(), user, root)
	require.NoError(t, err)
	snapshot, err := manager.FinalizeTurnSnapshot(t.Context(), user, root, before.TreeOID, after.TreeOID, "before", "after")
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	require.ElementsMatch(t, names, snapshot.ChangedFiles)
	preview, err := manager.PreviewChanges(t.Context(), user, root, snapshot.BeforeOID, snapshot.AfterOID)
	require.NoError(t, err)
	require.Equal(t, snapshot.ChangedFiles, preview.Files)
}

func TestCommitSelectionRejectsUnselectedDescendants(t *testing.T) {
	manager, user, root := changeFixture(t)
	item := filepath.Join(root, "item")
	require.NoError(t, os.WriteFile(item, []byte("original"), 0o644))
	preview, err := manager.PreviewChanges(t.Context(), user, root, "", "")
	require.NoError(t, err)
	_, err = manager.GitCommit(t.Context(), user, root, "initial", preview.Version)
	require.NoError(t, err)
	require.NoError(t, os.Remove(item))
	require.NoError(t, os.Mkdir(item, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(item, "child"), []byte("new"), 0o644))
	preview, err = manager.PreviewChanges(t.Context(), user, root, "", "")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"item", "item/child"}, preview.Files)
	_, err = manager.GitCommit(t.Context(), user, root, "delete only", preview.Version, "item")
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	unchanged, err := manager.PreviewChanges(t.Context(), user, root, "", "")
	require.NoError(t, err)
	require.Equal(t, preview.Version, unchanged.Version)
	_, err = manager.GitCommit(t.Context(), user, root, "replace", preview.Version, preview.Files...)
	require.NoError(t, err)
}

func TestCommitMatchesPreviewAndRefusesChanges(t *testing.T) {
	manager, user, root := changeFixture(t)
	ctx := context.Background()
	git := func(args ...string) string {
		out, err := manager.runGit(ctx, user, root, nil, args...)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}
	write := func(name, content string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o644))
	}
	preview := func() ChangePreview {
		result, err := manager.PreviewChanges(ctx, user, root, "", "")
		require.NoError(t, err)
		return result
	}
	write("a", "one")
	initial := preview()
	require.Equal(t, []string{"a"}, initial.Files)
	_, err := manager.GitCommit(ctx, user, root, "first", initial.Version)
	require.NoError(t, err)
	write("b", "staged")
	git("add", "b")
	write("c", "new")
	seen := preview()
	require.Equal(t, []string{"b", "c"}, seen.Files)
	require.Contains(t, seen.Diff, "+staged")
	require.Contains(t, seen.Diff, "+new")
	write("a", "later")
	_, err = manager.GitCommit(ctx, user, root, "stale", seen.Version)
	require.ErrorIs(t, err, tenant.ErrFileChanged)
	require.Equal(t, "b", git("diff", "--cached", "--name-only"))
	seen = preview()
	require.Equal(t, []string{"a", "b", "c"}, seen.Files)
	_, err = manager.GitCommit(ctx, user, root, "all", seen.Version)
	require.NoError(t, err)
	require.Equal(t, strings.Join(seen.Files, "\n"), git("diff", "--name-only", "HEAD~", "HEAD"))
	require.Empty(t, git("status", "--porcelain"))
	write("b", "partial")
	git("add", "b")
	write("file[1]", "selected")
	write("file1", "unselected")
	selection := preview()
	_, err = manager.GitCommit(ctx, user, root, "invalid", selection.Version, "*")
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	_, err = manager.GitCommit(ctx, user, root, "selected", selection.Version, "file[1]")
	require.NoError(t, err)
	require.Equal(t, "file[1]", git("diff", "--name-only", "HEAD~", "HEAD"))
	require.Equal(t, "b", git("diff", "--cached", "--name-only"))
	require.Equal(t, "file1", git("ls-files", "--others"))
	for _, content := range []string{"more", "staged"} {
		write("b", content)
		_, err = manager.PreviewChanges(ctx, user, root, "", "")
		require.ErrorContains(t, err, "部分内容已暂存")
		require.Equal(t, "partial", git("show", ":b"))
	}
}

func TestUndoSnapshotFileAndRetainPairs(t *testing.T) {
	m, tc, root := changeFixture(t)
	ctx := t.Context()
	capture := func(content string) string {
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte(content), 0644))
		tree, err := m.CaptureTree(ctx, tc, root)
		require.NoError(t, err)
		return tree.TreeOID
	}
	before := capture("old")
	require.NoError(t, os.WriteFile(filepath.Join(root, "other"), []byte("keep"), 0644))
	after := capture("new")
	snap, err := m.FinalizeTurnSnapshot(ctx, tc, root, before, after, "before", "after")
	require.NoError(t, err)
	preview, err := m.PreviewChanges(ctx, tc, root, snap.BeforeOID, snap.AfterOID, "a.txt")
	require.NoError(t, err)
	require.Equal(t, []string{"a.txt"}, preview.Files)
	require.Contains(t, preview.Diff, "-old")
	require.NoError(t, m.UndoDirectoryChanges(ctx, tc, root, snap.BeforeOID, snap.AfterOID, "", false, "a.txt"))
	require.FileExists(t, filepath.Join(root, "other"))
	content, err := os.ReadFile(filepath.Join(root, "a.txt"))
	require.NoError(t, err)
	require.Equal(t, "old", string(content))
	m.pruneSnapshotRefs(ctx, tc, root, 1)
	refs, err := m.runGit(ctx, tc, root, nil, "for-each-ref", "--format=%(objectname)", "refs/im-xiaoming/snapshots")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{snap.BeforeOID, snap.AfterOID}, strings.Fields(refs))
	_, err = m.CaptureSnapshot(ctx, tc, root, "manual")
	require.NoError(t, err)
	m.pruneSnapshotRefs(ctx, tc, root, 1)
	refs, err = m.runGit(ctx, tc, root, nil, "for-each-ref", "--format=%(objectname)", "refs/im-xiaoming/snapshots")
	require.NoError(t, err)
	require.Len(t, strings.Fields(refs), 1)
}
