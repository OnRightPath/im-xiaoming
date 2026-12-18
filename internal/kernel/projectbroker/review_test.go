package projectbroker

import (
	"errors"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/pkg/runner"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func exportAll(t *testing.T, dir string) (*Snapshot, error) {
	catalog, err := new(Scanner).Scan(t.Context(), dir, nil)
	if err != nil {
		return nil, err
	}
	return catalog.Select(t.Context(), dir, slices.Collect(maps.Keys(catalog.Files)))
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	file := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
	require.NoError(t, os.WriteFile(file, []byte(text), 0600))
}

func TestExportFiltersAndPatchBoundary(t *testing.T) {
	dir := t.TempDir()
	for path, text := range map[string]string{"src/main.go": "package main", ".env": "hidden", "sub/.git/config": "hidden", "token.json": "x", "notes.txt": "sk-" + strings.Repeat("a", 28), "binary": "\x00", "personal": "a@foo.invalid", "secret.pem": "hidden", "passwords": "password = 'hidden'"} {
		put(t, dir, path, text)
	}
	require.NoError(t, os.Symlink("src/main.go", filepath.Join(dir, "link")))
	put(t, dir, "shared", "shared")
	require.NoError(t, os.Link(filepath.Join(dir, "shared"), filepath.Join(dir, "hardlink")))
	snap, err := exportAll(t, dir)
	require.NoError(t, err)
	require.Equal(t, map[string]runner.File{"src/main.go": {Text: "package main", Mode: 0600}}, snap.Files)
	for _, name := range []string{"../x", "/etc/xx", "node_modules/a", "a/.env.local", "a/../x", "a/.git/config", "file\u202e.txt", "a\\b", "x\ny", "id_rsa"} {
		_, err = snap.Prepare(map[string]*runner.File{name: {Text: "ok"}})
		require.Error(t, err, name)
	}
	for _, changes := range []map[string]*runner.File{
		{"missing": nil}, {"src/main.go": {Text: "x", Mode: 04777}}, {"bin": {Text: "\x00"}}, {"src/main.go": {Text: strings.Repeat("x", runner.MaxFile+1)}}, {"x": {}, "x/sub": {}},
	} {
		_, err = snap.Prepare(changes)
		require.Error(t, err)
	}
	edits, err := snap.Prepare(map[string]*runner.File{"src/main.go": {Text: "new", Mode: 0777}, "notes.txt": {Text: "hidden overwrite"}})
	require.NoError(t, err)
	p := Patch{Root: snap.Root, Edits: edits}
	require.ErrorIs(t, p.Apply(dir, false, false, nil), ErrConflict)
	require.NoError(t, os.Rename(filepath.Join(dir, "src"), filepath.Join(dir, "renamed")))
	require.NoError(t, os.Symlink("renamed", filepath.Join(dir, "src")))
	p.Edits = edits[1:]
	require.ErrorIs(t, p.Apply(dir, false, false, nil), ErrConflict)
}

func TestPartialCommitRecoveryAndScopedRollback(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a", "dirty")
	put(t, dir, "d", "delete")
	snap, err := exportAll(t, dir)
	require.NoError(t, err)
	changes := map[string]*runner.File{"a": {Text: "after", Mode: 0644}, "new/x": {Text: "new", Mode: 0755}, "d": nil}
	edits, err := snap.Prepare(changes)
	require.NoError(t, err)
	p := Patch{Root: snap.Root, Edits: edits, Scope: Scope{User: 1, Thread: "T"}}
	saved := t.TempDir()
	v, err := p.Save(saved)
	require.NoError(t, err)
	_, err = Load(saved, Scope{User: 2}, v)
	require.Error(t, err)
	reload, err := Load(saved, p.Scope, v)
	require.NoError(t, err)
	put(t, dir, "a", "after")
	require.ErrorIs(t, reload.Apply(dir, false, false, nil), ErrConflict)
	require.NoError(t, reload.Apply(dir, true, true, nil))
	require.NoError(t, reload.Apply(dir, false, false, nil))
	info, err := os.Stat(filepath.Join(dir, "a"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	put(t, dir, "a", "independent edit")
	require.ErrorIs(t, p.Apply(dir, true, false, nil), ErrConflict)
	put(t, dir, "a", "after")
	put(t, dir, "unrelated", "keep")
	require.NoError(t, p.Apply(dir, true, false, nil))
	for name, want := range map[string]string{"a": "dirty", "d": "delete", "unrelated": "keep"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		require.Equal(t, want, string(b))
	}
	_, err = os.Stat(filepath.Join(dir, "new/x"))
	require.True(t, errors.Is(err, os.ErrNotExist))
	put(t, saved, v.ID, "{}")
	_, err = Load(saved, p.Scope, v)
	require.Error(t, err)
}

func TestBatchCompensatesFailedLaterWrite(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a", "prior")
	snap, err := exportAll(t, dir)
	require.NoError(t, err)
	edits, err := snap.Prepare(map[string]*runner.File{"a": {Text: "change"}, "z/x": {Text: "new"}})
	require.NoError(t, err)
	// A non-directory parent is rejected before any write.
	put(t, dir, "z", "occupied")
	err = (Patch{Root: snap.Root, Edits: edits}).Apply(dir, false, false, nil)
	require.ErrorIs(t, err, ErrConflict)
	b, _ := os.ReadFile(filepath.Join(dir, "a"))
	require.Equal(t, "prior", string(b))
}

func TestCommitFailureRestoresBatchAndPreservesConcurrentEdits(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a", "original")
	put(t, dir, "b", "unrelated")
	snap, err := exportAll(t, dir)
	require.NoError(t, err)
	edits, err := snap.Prepare(map[string]*runner.File{"a": {Text: "new"}, "b": nil, "c": {Text: "created"}})
	require.NoError(t, err)
	p := Patch{Root: snap.Root, Edits: edits}
	failure := errors.New("failed to finalize snapshot")
	err = p.Apply(dir, false, false, func() error {
		put(t, dir, "a", "from editor")
		return failure
	})
	require.ErrorIs(t, err, failure)
	require.ErrorIs(t, err, ErrConflict)
	for path, want := range map[string]string{"a": "from editor", "b": "unrelated"} {
		got, err := os.ReadFile(filepath.Join(dir, path))
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
	require.NoFileExists(t, filepath.Join(dir, "c"))
}

func TestSweepPreservesInterruptedPatch(t *testing.T) {
	dir := t.TempDir()
	p := Patch{Scope: Scope{User: 1, Thread: "thread"}, Edits: []Edit{{Path: "a", After: &runner.File{Text: "after"}}}}
	saved, err := p.Save(dir)
	require.NoError(t, err)
	path := filepath.Join(dir, saved.ID)
	old := time.Now().Add(-8 * ReviewTTL)
	require.NoError(t, os.Chtimes(path, old, old))
	Sweep(dir, func(scope Scope, id string) bool { return scope == p.Scope && id == saved.ID })
	require.FileExists(t, path)
	Sweep(dir, func(Scope, string) bool { return false })
	require.NoFileExists(t, path)
}
