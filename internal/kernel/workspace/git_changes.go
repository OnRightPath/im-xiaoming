package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
)

type ChangePreview struct {
	Files   []string `json:"files"`
	Diff    string   `json:"diff"`
	Version string   `json:"version,omitempty"`
}

func (m *Manager) temporaryIndex(tc *tenant.Context) (map[string]string, func(), error) {
	path, err := m.createTempIndexPath(tc)
	if err != nil {
		return nil, nil, err
	}
	return map[string]string{"GIT_INDEX_FILE": path}, func() {
		_ = os.Remove(path)
		_ = os.Remove(path + ".lock")
	}, nil
}

type commitPlan struct {
	base, index, tree string
}

func gitPaths(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
}

func (m *Manager) changedPaths(ctx context.Context, tc *tenant.Context, root, from, to string) ([]string, error) {
	names, err := m.runGit(ctx, tc, root, nil, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", "--end-of-options", from, to)
	return gitPaths(names), err
}

func firstOverlap(left, right []string) string {
	names := make(map[string]bool, len(left))
	for _, name := range left {
		names[name] = true
	}
	for _, name := range right {
		if names[name] {
			return name
		}
	}
	return ""
}

func (plan commitPlan) version() string {
	return plan.base + ":" + plan.index + ":" + plan.tree
}

func (m *Manager) planCommit(ctx context.Context, tc *tenant.Context, root string, env map[string]string) (commitPlan, error) {
	var plan commitPlan
	head, err := m.runGit(ctx, tc, root, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		if _, checkErr := m.runGit(ctx, tc, root, nil, "symbolic-ref", "-q", "HEAD"); checkErr != nil {
			return plan, err
		}
		head, err = m.runGit(ctx, tc, root, nil, "hash-object", "-w", "-t", "tree", "--stdin")
		if err != nil {
			return plan, err
		}
	}
	plan.base = strings.TrimSpace(head)
	index, err := m.runGit(ctx, tc, root, nil, "write-tree")
	if err != nil {
		return plan, err
	}
	plan.index = strings.TrimSpace(index)
	if _, err = m.runGit(ctx, tc, root, env, "read-tree", plan.index); err != nil {
		return plan, err
	}
	if _, err = m.runGit(ctx, tc, root, env, "add", "-A"); err != nil {
		return plan, err
	}
	tree, err := m.runGit(ctx, tc, root, env, "write-tree")
	if err != nil {
		return plan, err
	}
	plan.tree = strings.TrimSpace(tree)
	if plan.index != plan.tree {
		staged, err := m.changedPaths(ctx, tc, root, plan.base, plan.index)
		if err != nil {
			return plan, err
		}
		changed, err := m.changedPaths(ctx, tc, root, plan.index, plan.tree)
		if err != nil {
			return plan, err
		}
		if name := firstOverlap(staged, changed); name != "" {
			return plan, fmt.Errorf("%w: %s 部分内容已暂存，请先在 Git 中确认", policy.ErrInvalidInput, name)
		}
	}
	return plan, nil
}

func (m *Manager) PreviewChanges(ctx context.Context, tc *tenant.Context, rootPath, from, to string, paths ...string) (ChangePreview, error) {
	var preview ChangePreview
	root, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return preview, err
	}
	if from == "" && to == "" {
		if _, err := os.Stat(filepath.Join(root, ".git")); errors.Is(err, os.ErrNotExist) {
			return preview, nil
		}
		if tc != nil && tc.ScopedWorkspaceReadOnly {
			return m.previewReadOnlyWorkingTree(ctx, tc, root)
		}
		defer m.LockWrites(root)()
		env, cleanup, err := m.temporaryIndex(tc)
		if err != nil {
			return preview, err
		}
		defer cleanup()
		plan, err := m.planCommit(ctx, tc, root, env)
		if err != nil {
			return preview, err
		}
		from, to = plan.base, plan.tree
		preview.Version = plan.version()
	} else if validateOID(from) != nil || validateOID(to) != nil {
		return preview, policy.ErrInvalidInput
	}
	preview.Files, err = m.changedPaths(ctx, tc, root, from, to)
	if err != nil {
		return preview, err
	}
	if len(paths) > 0 {
		if len(paths) != 1 || !slices.Contains(preview.Files, paths[0]) {
			return ChangePreview{}, policy.ErrInvalidInput
		}
		preview.Files = paths
		preview.Diff, err = m.runGit(ctx, tc, root, nil, "--literal-pathspecs", "diff", "--unified=0", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--end-of-options", from, to, "--", paths[0])
	} else if len(preview.Files) > 0 {
		preview.Diff, err = m.runGit(ctx, tc, root, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--end-of-options", from, to)
	}
	return preview, err
}

// previewReadOnlyWorkingTree computes a strictly read-only working-tree diff without
// writing into .git/objects (safe under bwrap --ro-bind and view-only shared workspaces).
func (m *Manager) previewReadOnlyWorkingTree(ctx context.Context, tc *tenant.Context, root string) (ChangePreview, error) {
	var preview ChangePreview
	seen := map[string]bool{}
	var diffParts []string

	if _, err := m.runGit(ctx, tc, root, nil, "rev-parse", "--verify", "HEAD"); err == nil {
		namesRaw, err := m.runGit(ctx, tc, root, nil, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", "HEAD")
		if err != nil {
			return preview, err
		}
		for _, f := range gitPaths(namesRaw) {
			if f != "" && !seen[f] {
				seen[f] = true
				preview.Files = append(preview.Files, f)
			}
		}
		if len(preview.Files) > 0 {
			trackedDiff, err := m.runGit(ctx, tc, root, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "HEAD")
			if err != nil {
				return preview, err
			}
			if trackedDiff != "" {
				diffParts = append(diffParts, trackedDiff)
			}
		}
	}

	if untrackedRaw, err := m.runGit(ctx, tc, root, nil, "ls-files", "--others", "--exclude-standard", "-z"); err == nil {
		const maxUntrackedPreviewBytes = 64 * 1024
		const maxUntrackedFilesInDiff = 20
		untrackedRendered := 0
		for _, f := range gitPaths(untrackedRaw) {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			preview.Files = append(preview.Files, f)
			if untrackedRendered >= maxUntrackedFilesInDiff {
				continue
			}
			raw, size, rErr := tenant.ReadRegularFileInRoot(root, f, maxUntrackedPreviewBytes)
			if rErr != nil || size > maxUntrackedPreviewBytes || strings.ContainsRune(string(raw), 0) {
				continue
			}
			untrackedRendered++
			lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
			var b strings.Builder
			fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", f, f, f, len(lines))
			for _, line := range lines {
				b.WriteByte('+')
				b.WriteString(line)
				b.WriteByte('\n')
			}
			diffParts = append(diffParts, b.String())
		}
	}

	preview.Diff = strings.Join(diffParts, "")
	return preview, nil
}

func (m *Manager) selectCommitFiles(ctx context.Context, tc *tenant.Context, root string, env map[string]string, plan commitPlan, files []string) error {
	names, err := m.changedPaths(ctx, tc, root, plan.base, plan.tree)
	if err != nil {
		return err
	}
	changed := make(map[string]bool, len(names))
	for _, name := range names {
		changed[name] = true
	}
	selected := make(map[string]bool, len(files))
	for _, name := range files {
		if name == "" || !changed[name] {
			return fmt.Errorf("%w: file not in preview: %s", policy.ErrInvalidInput, name)
		}
		selected[name] = true
	}
	if _, err := m.runGit(ctx, tc, root, env, "read-tree", plan.base); err != nil {
		return err
	}
	args := append([]string{"--literal-pathspecs", "reset", "-q", plan.tree, "--"}, files...)
	if _, err := m.runGit(ctx, tc, root, env, args...); err != nil {
		return err
	}
	actual, err := m.runGit(ctx, tc, root, env, "diff", "--cached", "--no-renames", "--name-only", "-z", plan.base)
	if err != nil {
		return err
	}
	for _, name := range gitPaths(actual) {
		if !selected[name] {
			return fmt.Errorf("%w: 操作会包含未选中的文件 %s，请重新选择", policy.ErrInvalidInput, name)
		}
		delete(selected, name)
	}
	if len(selected) != 0 {
		return fmt.Errorf("%w: 待提交文件与所选文件不一致，请重新选择", policy.ErrInvalidInput)
	}
	return nil
}

func (m *Manager) GitCommit(ctx context.Context, tc *tenant.Context, rootPath, message, version string, files ...string) (string, error) {
	root, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(message) == "" || version == "" {
		return "", policy.ErrInvalidInput
	}
	defer m.LockWrites(root)()
	env, cleanup, err := m.temporaryIndex(tc)
	if err != nil {
		return "", err
	}
	defer cleanup()
	plan, err := m.planCommit(ctx, tc, root, env)
	if err != nil {
		return "", err
	}
	if plan.version() != version {
		return "", tenant.ErrFileChanged
	}
	if len(files) > 0 {
		if err := m.selectCommitFiles(ctx, tc, root, env, plan, files); err != nil {
			return "", err
		}
	}
	env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = tc.DisplayName, tc.DisplayName
	env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = tc.Username+"@im-xiaoming.local", tc.Username+"@im-xiaoming.local"
	if _, err := m.runGit(ctx, tc, root, env, "commit", "--no-verify", "-m", message); err != nil {
		return "", err
	}
	oid, err := m.runGit(ctx, tc, root, nil, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	oid = strings.TrimSpace(oid)
	index, err := m.runGit(ctx, tc, root, nil, "write-tree")
	if err != nil || strings.TrimSpace(index) != plan.index {
		return oid, fmt.Errorf("已提交 %s，暂存区发生变化，请检查 Git 状态", oid)
	}
	syncArgs := []string{"read-tree", plan.tree}
	if len(files) > 0 {
		syncArgs = append([]string{"--literal-pathspecs", "reset", "-q", plan.tree, "--"}, files...)
	}
	if _, err := m.runGit(ctx, tc, root, nil, syncArgs...); err != nil {
		return oid, fmt.Errorf("已提交 %s，暂存区同步失败: %w", oid, err)
	}
	return oid, nil
}

func (m *Manager) UndoChanges(ctx context.Context, tc *tenant.Context, rootPath, before, after string) error {
	return m.UndoDirectoryChanges(ctx, tc, rootPath, before, after, "", false)
}

func (m *Manager) UndoDirectoryChanges(ctx context.Context, tc *tenant.Context, rootPath, before, after, key string, linked bool, files ...string) error {
	if key != "" && len(files) == 0 || linked && key == "" {
		return policy.ErrInvalidInput
	}
	root, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return err
	}
	if validateOID(before) != nil || validateOID(after) != nil {
		return policy.ErrInvalidInput
	}
	unlock, err := m.ReserveWrites(ctx, root)
	if err != nil {
		return err
	}
	defer unlock()
	if key != "" {
		if err = m.CheckShared(ctx, tc, root, key, linked); err != nil {
			return err
		}
	}
	if len(files) > 0 {
		env, cleanup, err := m.temporaryIndex(tc)
		if err != nil {
			return err
		}
		defer cleanup()
		if err := m.selectCommitFiles(ctx, tc, root, env, commitPlan{base: after, tree: before}, files); err != nil {
			return err
		}
		tree, err := m.runGit(ctx, tc, root, env, "write-tree")
		if err != nil {
			return err
		}
		before = strings.TrimSpace(tree)
	}
	return m.applyTreeChanges(ctx, tc, root, after, before, 0)
}

func (m *Manager) applyTreeChanges(ctx context.Context, tc *tenant.Context, root, after, before string, limit int) error {
	env, cleanup, err := m.temporaryIndex(tc)
	if err != nil {
		return err
	}
	defer cleanup()
	patch, err := m.gitOutput(ctx, tc, root, nil, "", limit, "diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-renames", "--full-index", "--end-of-options", after, before)
	if err != nil {
		return err
	}
	if patch == "" {
		return nil
	}
	if _, err := m.runGit(ctx, tc, root, env, "read-tree", after); err != nil {
		return err
	}
	if _, err := m.runGit(ctx, tc, root, env, "update-index", "-q", "--refresh"); err != nil {
		return err
	}
	dirty, err := m.runGit(ctx, tc, root, env, "diff-files", "--name-only", "--no-renames", "-z")
	if err != nil {
		return err
	}
	if dirty != "" {
		touched, err := m.changedPaths(ctx, tc, root, after, before)
		if err != nil {
			return err
		}
		if firstOverlap(touched, gitPaths(dirty)) != "" {
			return tenant.ErrFileChanged
		}
	}
	if _, err := m.runGitWithStdin(ctx, tc, root, env, patch, "apply", "--index", "--whitespace=nowarn", "-"); err != nil {
		return fmt.Errorf("%w: %v", tenant.ErrFileChanged, err)
	}
	return nil
}
