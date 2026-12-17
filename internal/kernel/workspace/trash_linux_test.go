package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestTrashMovesSymlinkRatherThanItsTarget(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	runtime := filepath.Join(base, "runtime")
	for _, dir := range []string{workspace, runtime} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workspace, "target"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(policy.NewGate(nil), sandbox.NewEngine("none", false))
	tc := &tenant.Context{UserID: 1, WorkspaceRoot: workspace, RuntimeRoot: runtime}
	token, err := mgr.Trash(tc, workspace, "link", "")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "target")); err != nil || string(data) != "keep" {
		t.Fatalf("target changed: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(workspace, "link")); !os.IsNotExist(err) {
		t.Fatalf("link still present: %v", err)
	}
	if _, err := mgr.Trash(tc, workspace, "link", token); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(workspace, "link")); err != nil || target != "target" {
		t.Fatalf("link not restored: %q, %v", target, err)
	}
}
