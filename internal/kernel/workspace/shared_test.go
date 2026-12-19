package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestSharedBuildAndSelectiveRestore(test *testing.T) {
	manager, user, root := changeFixture(test)
	ctx := test.Context()
	write := func(name, data string) {
		path := filepath.Join(root, name)
		require.NoError(test, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(test, os.WriteFile(path, []byte(data), 0644))
	}
	capture := func() string {
		tree, err := manager.captureTreeInRepo(ctx, user, root)
		require.NoError(test, err)
		return tree
	}
	names := []string{"node_modules", ".venv", ".cache", "__pycache__", "dist", "target"}
	write(".git/info/exclude", "")
	write("main", "before")
	write("notes", "before")
	before := capture()
	for _, name := range names {
		write(name+"/out", "build")
	}
	require.Equal(test, before, capture())
	write(".gitignore", "/"+strings.Join(names, "/\n/")+"\n")
	write("src/dist/file", "source")
	write("notes", "manual")
	write("main", "staged")
	_, err := manager.runGit(ctx, user, root, nil, "add", "main")
	require.NoError(test, err)
	write("main", "edited")
	after := capture()
	paths, err := manager.changedPaths(ctx, user, root, before, after)
	require.NoError(test, err)
	require.ElementsMatch(test, []string{".gitignore", "main", "notes", "src/dist/file"}, paths)
	key, err := manager.DirectoryKey(user, root, false)
	require.NoError(test, err)
	restore := func(files ...string) error {
		return manager.UndoDirectoryChanges(ctx, user, root, before, after, key, false, files...)
	}
	require.Error(test, restore())
	require.Error(test, restore("unknown"))
	write("main", "later")
	require.ErrorIs(test, restore("main"), tenant.ErrFileChanged)
	write("main", "edited")
	require.NoError(test, restore("main"))
	for name, expected := range map[string]string{"main": "before", "notes": "manual"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(test, err)
		require.Equal(test, expected, string(data))
	}
	staged, err := manager.runGit(ctx, user, root, nil, "show", ":main")
	require.NoError(test, err)
	require.Equal(test, "staged", staged)
}

func TestMergeOutputLimit(test *testing.T) {
	manager, user, root := changeFixture(test)
	require.NoError(test, os.WriteFile(filepath.Join(root, "large"), []byte(strings.Repeat("data", mergeLimit/4+1)), 0644))
	output, err := manager.gitOutput(test.Context(), user, root, nil, "", mergeLimit, "diff", "--no-index", "/dev/null", "large")
	require.ErrorContains(test, err, "4 MiB")
	require.Empty(test, output)
}

func TestDirectoryBoundaries(test *testing.T) {
	manager, user, root := changeFixture(test)
	key, err := manager.DirectoryKey(user, root, false)
	require.NoError(test, err)
	check := func() error { return manager.CheckShared(test.Context(), user, root, key, false) }
	require.NoError(test, check())
	external := filepath.Join(test.TempDir(), "outside")
	require.NoError(test, os.WriteFile(external, []byte("private"), 0600))
	link := filepath.Join(root, "linked")
	require.NoError(test, os.Link(external, link))
	require.Error(test, check())
	require.NoError(test, os.Remove(link))
	alias := filepath.Join(test.TempDir(), "alias")
	require.NoError(test, os.Symlink(root, alias))
	_, err = manager.DirectoryKey(user, alias, false)
	require.Error(test, err)
	_, err = manager.runGit(test.Context(), user, root, nil, "config", "filter.demo.clean", "false")
	require.NoError(test, err)
	require.ErrorContains(test, check(), "过滤器")
}

func TestReserveWritesCancellation(test *testing.T) {
	manager, _, root := changeFixture(test)
	other := test.TempDir()
	release, err := manager.ReserveWrites(test.Context(), root)
	require.NoError(test, err)
	defer release()
	ctx, cancel := context.WithTimeout(test.Context(), 30*time.Millisecond)
	defer cancel()
	_, err = manager.ReserveWrites(ctx, other, filepath.Join(root, "child"))
	require.ErrorIs(test, err, context.DeadlineExceeded)
	free, err := manager.ReserveWrites(test.Context(), other)
	require.NoError(test, err)
	free()
}

func BenchmarkSharedPreflightAndSnapshot(bench *testing.B) {
	root := bench.TempDir()
	user := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: root, RuntimeRoot: bench.TempDir()}
	manager := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	require.NoError(bench, manager.InitGit(bench.Context(), user, root))
	for index := range 256 {
		data := fmt.Sprintf("%04d", index) + strings.Repeat("x", 16384-4)
		require.NoError(bench, os.WriteFile(filepath.Join(root, fmt.Sprintf("part-%d", index)), []byte(data), 0644))
	}
	key, err := manager.DirectoryKey(user, root, false)
	require.NoError(bench, err)
	_, err = manager.CaptureTree(bench.Context(), user, root)
	require.NoError(bench, err)
	bench.ReportAllocs()
	bench.ResetTimer()
	for bench.Loop() {
		require.NoError(bench, manager.CheckShared(bench.Context(), user, root, key, false))
		_, err := manager.CaptureTree(bench.Context(), user, root)
		require.NoError(bench, err)
	}
}
