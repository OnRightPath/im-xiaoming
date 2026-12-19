package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/tenant"
)

// Serialize only overlapping roots. Different tenants can have aliases for
// the same project, and a nested workspace can modify its parent's files.
func (m *Manager) LockWrites(dir string) func() {
	unlock, _ := m.ReserveWrites(context.Background(), dir)
	return unlock
}

func (m *Manager) ReserveWrites(ctx context.Context, dirs ...string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, wait := m.TryReserveWrites(dirs...)
		if wait == nil {
			return unlock, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func (m *Manager) TryReserveWrites(dirs ...string) (func(), <-chan struct{}) {
	keys := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		keys = append(keys, strings.TrimRight(filepath.Clean(dir), "/")+"/")
	}
	m.writeMu.Lock()
	for _, key := range keys {
		for root, done := range m.writes {
			if strings.HasPrefix(root, key) || strings.HasPrefix(key, root) {
				m.writeMu.Unlock()
				return nil, done
			}
		}
	}
	done := make(chan struct{})
	for _, key := range keys {
		m.writes[key] = done
	}
	m.writeMu.Unlock()
	return func() {
		m.writeMu.Lock()
		for _, key := range keys {
			delete(m.writes, key)
		}
		close(done)
		m.writeMu.Unlock()
	}, nil
}

func (m *Manager) ProjectCatalog(ctx context.Context, tc *tenant.Context, dir string, accepted []string) (*projectbroker.Catalog, error) {
	root, _, err := m.policy.AuthorizeWorkspacePath(tc, dir, "")
	if err != nil {
		return nil, err
	}
	select {
	case m.scanSlots <- struct{}{}:
		defer func() { <-m.scanSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Do not silently switch to exporting untracked files if Git fails.
	var tracked []string
	for parent := root; ; parent = filepath.Dir(parent) {
		if _, e := os.Lstat(filepath.Join(parent, ".git")); e == nil {
			list, e := m.runGit(ctx, tc, root, nil, "ls-files", "--cached", "-z", "--", ".")
			if e != nil {
				return nil, e
			}
			tracked = []string{}
			if list != "" {
				tracked = strings.Split(strings.TrimSuffix(list, "\x00"), "\x00")
			}
			tracked = append(tracked, accepted...)
			break
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		if parent == filepath.Dir(parent) || (!tc.IsAdmin() && parent == tc.WorkspaceRoot) {
			break
		}
	}
	return m.scanner.Scan(ctx, root, tracked)
}
