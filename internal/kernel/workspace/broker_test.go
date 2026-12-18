package workspace

import (
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceWriteLocksCoverNestedRootsOnly(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(nil, nil)
	release := m.LockWrites(filepath.Join(dir, "work"))
	locked := func(name string) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer m.LockWrites(filepath.Join(dir, name))()
			close(done)
		}()
		return done
	}
	peer, child := locked("work-other"), locked("work/src")
	select {
	case <-peer:
	case <-time.After(time.Second):
		release()
		t.Fatal("unrelated workspace blocked")
	}
	select {
	case <-child:
		release()
		t.Fatal("nested workspace bypassed write lock")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case <-child:
	case <-time.After(time.Second):
		t.Fatal("nested workspace still locked")
	}
}
