package projectbroker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareChangesAndConflicts(t *testing.T) {
	a, b := File{Hash: [32]byte{1}}, File{Hash: [32]byte{2}}
	changes, err := Compare(Manifest{"edit": a, "delete": a}, Manifest{"edit": b, "add": b}, Manifest{"edit": b, "delete": a, "add": a})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 || changes[0].Path != "add" || !changes[0].Conflict || changes[1].Path != "delete" || changes[1].Conflict || changes[2].Path != "edit" || !changes[2].Conflict {
		t.Fatalf("unexpected changes: %+v", changes)
	}
	if !errors.Is(CheckConflicts(changes), ErrConflict) {
		t.Fatal("expected conflict")
	}
	if _, err := Compare(Manifest{"../secret": a}, nil, nil); err == nil {
		t.Fatal("accepted escaping path")
	}
}

func TestCaptureRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := Capture(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 {
		t.Fatalf("unexpected manifest: %v", first)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Capture(dir); err == nil {
		t.Fatal("accepted symlink")
	}
}
