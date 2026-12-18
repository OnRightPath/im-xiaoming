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
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	key := strings.TrimRight(filepath.Clean(dir), "/") + "/"
	m.writeMu.Lock()
	for {
		var wait chan struct{}
		for root, done := range m.writes {
			if strings.HasPrefix(root, key) || strings.HasPrefix(key, root) {
				wait = done
				break
			}
		}
		if wait == nil {
			break
		}
		m.writeMu.Unlock()
		<-wait
		m.writeMu.Lock()
	}
	done := make(chan struct{})
	m.writes[key] = done
	m.writeMu.Unlock()
	return func() {
		m.writeMu.Lock()
		delete(m.writes, key)
		close(done)
		m.writeMu.Unlock()
	}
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
