package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/runner"
)

var ErrDirectoryChanged = errors.New("共享目录或 Git 元数据已变化，请重新授权")

func (m *Manager) DirectoryKey(tc *tenant.Context, root string, linked bool) (string, error) {
	if !tc.IsAdmin() || !filepath.IsAbs(root) || isDisallowedSnapshotRoot(root) {
		return "", tenant.ErrForbidden
	}
	safe, _, err := m.policy.AuthorizeWorkspacePath(tc, root, "")
	if err != nil || safe != root {
		return "", tenant.ErrForbidden
	}
	id, err := projectbroker.DirectoryIdentity(root)
	if err != nil {
		return "", err
	}
	meta := filepath.Join(root, ".git")
	info, err := os.Lstat(meta)
	if err != nil || linked && !info.Mode().IsRegular() || !linked && !info.IsDir() {
		return "", ErrDirectoryChanged
	}
	var gitID projectbroker.Identity
	if linked {
		data, _, err := tenant.ReadRegularFileInRoot(root, ".git", 4096)
		if err != nil {
			return "", err
		}
		dir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
		if !ok || !filepath.IsAbs(dir) || filepath.Base(filepath.Dir(dir)) != "worktrees" {
			return "", ErrDirectoryChanged
		}
		meta = dir
	}
	gitID, err = projectbroker.DirectoryIdentity(meta)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(root, id, meta, gitID)))), nil
}

func (m *Manager) CheckShared(ctx context.Context, tc *tenant.Context, root, key string, linked bool) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case m.scanSlots <- struct{}{}:
		defer func() { <-m.scanSlots }()
	}
	actual, err := m.DirectoryKey(tc, root, linked)
	if err != nil || actual != key {
		return ErrDirectoryChanged
	}
	config, err := m.runGit(ctx, tc, root, nil, "config", "--name-only", "--list", "-z")
	if err != nil {
		return err
	}
	for _, name := range gitPaths(config) {
		if strings.HasPrefix(name, "filter.") || name == "core.worktree" || name == "core.alternaterefscommand" {
			return errors.New("项目包含外部 Git 过滤器或自定义工作区，请使用副本审阅")
		}
	}
	var base unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, root, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &base); err != nil {
		return err
	}
	if base.Mask&unix.STATX_MNT_ID == 0 {
		return tenant.ErrForbidden
	}
	return checkSharedDir(ctx, unix.AT_FDCWD, root, base.Mnt_id, true)
}

func checkSharedDir(ctx context.Context, parent int, name string, mount uint64, root bool) error {
	fd, err := unix.Openat(parent, name, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), name)
	defer dir.Close()
	var current unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &current); err != nil {
		return err
	}
	if current.Mask&unix.STATX_MNT_ID == 0 || current.Mnt_id != mount {
		return ErrDirectoryChanged
	}
	const fields = unix.STATX_MNT_ID | unix.STATX_NLINK | unix.STATX_TYPE
	for {
		names, err := dir.Readdirnames(128)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, child := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			if root && child == ".git" {
				continue
			}
			var stat unix.Statx_t
			if err := unix.Statx(fd, child, unix.AT_SYMLINK_NOFOLLOW, fields, &stat); err != nil {
				return err
			}
			kind := stat.Mode & unix.S_IFMT
			if stat.Mask&fields != fields || stat.Mnt_id != mount || child == ".git" || kind != unix.S_IFDIR && (kind != unix.S_IFLNK && kind != unix.S_IFREG || stat.Nlink != 1) {
				return errors.New("共享目录含嵌套仓库、子挂载、硬链接或特殊文件，请使用副本审阅")
			}
			if kind == unix.S_IFDIR {
				if err := checkSharedDir(ctx, fd, child, mount, false); err != nil {
					return err
				}
			}
		}
	}
}

func (m *Manager) CreateWorktree(ctx context.Context, tc *tenant.Context, root, parent, id, key string) error {
	if !runner.ValidID(id) || isDisallowedSnapshotRoot(parent) || !filepath.IsAbs(parent) {
		return tenant.ErrForbidden
	}
	if _, err := projectbroker.DirectoryIdentity(parent); err != nil {
		return err
	}
	if err := m.CheckShared(ctx, tc, root, key, false); err != nil {
		return err
	}
	dest := filepath.Join(parent, id)
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return tenant.ErrForbidden
	}
	if _, err := m.runGit(ctx, tc, root, nil, "worktree", "add", "--detach", "--", dest, "HEAD"); err != nil {
		return err
	}
	base, err := m.runGit(ctx, tc, dest, nil, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return err
	}
	_, err = m.runGit(ctx, tc, root, nil, "update-ref", "refs/im-xiaoming/merged/"+id, strings.TrimSpace(base), "")
	return err
}

func (m *Manager) PinBaseline(ctx context.Context, tc *tenant.Context, root, id, tree string) error {
	if !tc.IsAdmin() || !runner.ValidID(id) || validateOID(tree) != nil {
		return tenant.ErrForbidden
	}
	_, err := m.runGit(ctx, tc, root, nil, "update-ref", "refs/im-xiaoming/pending/"+id, tree, "")
	return err
}

func (m *Manager) ReleaseBaseline(ctx context.Context, tc *tenant.Context, root, id, tree string) error {
	if !tc.IsAdmin() || !runner.ValidID(id) || validateOID(tree) != nil {
		return tenant.ErrForbidden
	}
	_, err := m.runGit(ctx, tc, root, nil, "update-ref", "-d", "refs/im-xiaoming/pending/"+id, tree)
	return err
}

const mergeLimit = 4 << 20

type MergePlan struct {
	ChangePreview
	Base, Tip, Main string
}

func (m *Manager) PlanMerge(ctx context.Context, tc *tenant.Context, main, tree, id string) (MergePlan, error) {
	var plan MergePlan
	if !tc.IsAdmin() || !runner.ValidID(id) || filepath.Base(tree) != id {
		return plan, tenant.ErrForbidden
	}
	base, err := m.runGit(ctx, tc, main, nil, "rev-parse", "--verify", "refs/im-xiaoming/merged/"+id)
	if err != nil {
		return plan, err
	}
	plan.Base = strings.TrimSpace(base)
	if plan.Tip, err = m.captureTreeInRepo(ctx, tc, tree); err != nil {
		return plan, err
	}
	if plan.Main, err = m.captureTreeInRepo(ctx, tc, main); err != nil {
		return plan, err
	}
	names, err := m.gitOutput(ctx, tc, main, nil, "", mergeLimit, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", "--end-of-options", plan.Base, plan.Tip)
	plan.Files = gitPaths(names)
	if err == nil && len(plan.Files) > 0 {
		plan.Diff, err = m.gitOutput(ctx, tc, main, nil, "", mergeLimit, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--end-of-options", plan.Base, plan.Tip)
	}
	if err != nil {
		return plan, err
	}
	plan.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(id+":"+plan.Base+":"+plan.Tip+":"+plan.Main)))
	return plan, nil
}

func (m *Manager) ApplyMerge(ctx context.Context, tc *tenant.Context, main, id, version string, plan MergePlan) error {
	if !tc.IsAdmin() || !runner.ValidID(id) || version == "" || plan.Version != version {
		return tenant.ErrFileChanged
	}
	if len(plan.Files) == 0 {
		return policy.ErrInvalidInput
	}
	if err := m.applyTreeChanges(ctx, tc, main, plan.Base, plan.Tip, mergeLimit); err != nil {
		return err
	}
	_, err := m.runGit(ctx, tc, main, nil, "update-ref", "refs/im-xiaoming/merged/"+id, plan.Tip, plan.Base)
	return err
}
