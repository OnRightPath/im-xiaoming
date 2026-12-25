package workspace

import (
	"errors"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
	"im-xiaoming/internal/kernel/tenant"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type removedPath struct {
	user                  int64
	workspace, path, slot string
	mu                    sync.Mutex
	restored              bool
}

var deleted sync.Map

// Move only the selected entry. Pinned directory descriptors keep both ends
// confined, and RENAME_NOREPLACE protects a newly created file on undo.
func (m *Manager) Trash(tc *tenant.Context, dir, path, token string) (string, error) {
	if tc == nil {
		return "", errors.New("invalid trash location")
	}
	return m.TrashForOwner(tc.RuntimeRoot, tc, dir, path, token)
}

// TrashForOwner stores trashed entries under trashRuntimeRoot (the workspace owner's
// RuntimeRoot for cross-tenant collaborations) so a collaborator's own RW RuntimeRoot
// never receives owner files that would survive share revocation, while still binding
// undo authorization to tc.UserID.
func (m *Manager) TrashForOwner(trashRuntimeRoot string, tc *tenant.Context, dir, path, token string) (string, error) {
	safe, _, err := m.policy.AuthorizeWorkspacePath(tc, dir, ".")
	if err != nil {
		return "", err
	}
	defer m.LockWrites(safe)()
	target := path
	if !filepath.IsAbs(target) {
		target = filepath.Join(safe, target)
	}
	rel, err := relInsideRoot(safe, filepath.Clean(target))
	if err != nil || rel == "." || trashRuntimeRoot == "" {
		return "", errors.New("invalid trash location")
	}
	if err := os.MkdirAll(trashRuntimeRoot, 0o700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(safe)
	if err != nil {
		return "", err
	}
	defer root.Close()
	parent, err := root.Open(filepath.Dir(rel))
	if err != nil {
		return "", err
	}
	defer parent.Close()
	runtime, err := os.OpenRoot(trashRuntimeRoot)
	if err != nil {
		return "", err
	}
	defer runtime.Close()
	if err = runtime.Mkdir("trash", 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	bin, err := runtime.Open("trash")
	if err != nil {
		return "", err
	}
	defer bin.Close()
	name := filepath.Base(rel)
	if token != "" {
		v, ok := deleted.Load(token)
		if !ok {
			return "", errors.New("undo expired")
		}
		item := v.(*removedPath)
		item.mu.Lock()
		defer item.mu.Unlock()
		if item.restored || item.user != tc.UserID || item.workspace != safe || item.path != rel {
			return "", errors.New("invalid undo")
		}
		if err = unix.Renameat2(int(bin.Fd()), item.slot, int(parent.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
			return "", err
		}
		item.restored = true
		deleted.Delete(token)
		return "", nil
	}
	token = uuid.NewString()
	item := &removedPath{user: tc.UserID, workspace: safe, path: rel, slot: uuid.NewString()}
	if err = unix.Renameat2(int(parent.Fd()), name, int(bin.Fd()), item.slot, unix.RENAME_NOREPLACE); err != nil {
		return "", err
	}
	deleted.Store(token, item)
	base := trashRuntimeRoot
	time.AfterFunc(time.Minute, func() {
		item.mu.Lock()
		defer item.mu.Unlock()
		deleted.Delete(token)
		if item.restored {
			return
		}
		item.restored = true
		if r, e := os.OpenRoot(base); e == nil {
			defer r.Close()
			_ = r.RemoveAll(filepath.Join("trash", item.slot))
		}
	})
	return token, nil
}
