package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/gitignore"
)

const (
	maxPreviewBytes          = 2 * 1024 * 1024
	maxSnapshotRefs          = 100
	maxAutoInitSnapshotBytes = 256 * 1024 * 1024
	maxAutoInitSnapshotFiles = 8000
	autoInitPreflightTimeout = 400 * time.Millisecond
	snapshotIndexCacheName   = "im-xiaoming-snapshot.idx"
)

var validOIDRe = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

// lockedGitFlags disables all tenant-controllable git code-execution hooks/filters/pagers.
var lockedGitFlags = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=false",
	"-c", "core.pager=cat",
	"-c", "protocol.ext.allow=never",
	"-c", "credential.helper=",
}

type FileNode struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsDir    bool   `json:"isDir"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}

type GitStatus struct {
	IsRepo   bool          `json:"isRepo"`
	Branch   string        `json:"branch"`
	HeadOID  string        `json:"headOid"`
	Clean    bool          `json:"clean"`
	Modified []GitFileItem `json:"modified"`
	Staged   []GitFileItem `json:"staged"`
	Untrack  []GitFileItem `json:"untracked"`
}

type GitFileItem struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type SnapshotResult struct {
	OID          string   `json:"oid"`
	Branch       string   `json:"branch"`
	ChangedFiles []string `json:"changedFiles"`
	Skipped      bool     `json:"skipped,omitempty"`
	SkipReason   string   `json:"skipReason,omitempty"`
}

// TreeSnapshot captures a lightweight working-tree Git tree OID without creating commits or refs.
type TreeSnapshot struct {
	TreeOID string
}

// TurnSnapshotResult holds materialized before/after snapshot commit OIDs and changed file names.
type TurnSnapshotResult struct {
	BeforeOID    string
	AfterOID     string
	Branch       string
	ChangedFiles []string
}

// Manager provides PolicyGate + kernel os.Root enforced filesystem operations and
// OS-sandboxed native Git snapshots.
type Manager struct {
	writeMu   sync.Mutex
	writes    map[string]chan struct{}
	scanner   projectbroker.Scanner
	scanSlots chan struct{}
	policy    *policy.Gate
	sandbox   *sandbox.Engine
	ignore    *gitignore.Cache

	gitExecMu sync.RWMutex
	gitExecFn func(ctx context.Context, tc *tenant.Context, dir string, extraEnv map[string]string, stdin string, args ...string) (string, error)

	pruneMu       sync.Mutex
	pruningByRoot map[string]bool
}

func NewManager(gate *policy.Gate, sb *sandbox.Engine) *Manager {
	return &Manager{
		policy:        gate,
		writes:        make(map[string]chan struct{}),
		scanSlots:     make(chan struct{}, 2),
		sandbox:       sb,
		ignore:        gitignore.NewCache(),
		pruningByRoot: make(map[string]bool),
	}
}

func validateOID(oid string) error {
	if !validOIDRe.MatchString(oid) {
		return fmt.Errorf("%w: invalid git oid %q", policy.ErrInvalidInput, oid)
	}
	return nil
}

func openTenantRoot(safeRoot string) (*os.Root, error) {
	return os.OpenRoot(safeRoot)
}

func relInsideRoot(safeRoot, target string) (string, error) {
	rel, err := filepath.Rel(safeRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", tenant.ErrPathEscape
	}
	return rel, nil
}

func (m *Manager) ListDir(tc *tenant.Context, rootPath, relPath string) ([]FileNode, error) {
	safeRoot, target, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, relPath)
	if err != nil {
		return nil, err
	}
	rel, err := relInsideRoot(safeRoot, target)
	if err != nil {
		return nil, err
	}
	root, err := openTenantRoot(safeRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	dirFile, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer dirFile.Close()
	entries, err := dirFile.ReadDir(-1)
	if err != nil {
		return nil, err
	}

	matcher := m.ignore.ForDirScoped(safeRoot, safeRoot)
	out := make([]FileNode, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == ".git" || name == "node_modules" {
			continue
		}
		fullPath := filepath.Join(target, name)
		nodeRel, _ := filepath.Rel(safeRoot, fullPath)
		slashRel := filepath.ToSlash(nodeRel)
		if matcher != nil && matcher.Ignored(fullPath, e.IsDir()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, FileNode{
			Name:     name,
			Path:     slashRel,
			IsDir:    e.IsDir(),
			Size:     info.Size(),
			Modified: info.ModTime().UnixMilli(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (m *Manager) ReadFile(tc *tenant.Context, rootPath, relPath string) (string, int64, error) {
	safeRoot, target, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, relPath)
	if err != nil {
		return "", 0, err
	}
	rel, err := relInsideRoot(safeRoot, target)
	if err != nil {
		return "", 0, err
	}
	raw, size, err := tenant.ReadRegularFileInRoot(safeRoot, rel, maxPreviewBytes)
	if err != nil {
		return "", size, err
	}
	return string(raw), size, nil
}

func (m *Manager) WriteFile(tc *tenant.Context, rootPath, relPath, content string) error {
	safeRoot, target, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, relPath)
	if err != nil {
		return err
	}
	defer m.LockWrites(safeRoot)()
	rel, err := relInsideRoot(safeRoot, target)
	if err != nil || rel == "." {
		return tenant.ErrPathEscape
	}
	return tenant.WriteFileInRoot(safeRoot, rel, []byte(content), 0o644)
}

func (m *Manager) WriteFileStream(tc *tenant.Context, rootPath, relPath string, r io.Reader, maxBytes int64) (int64, error) {
	safeRoot, target, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, relPath)
	if err != nil {
		return 0, err
	}
	defer m.LockWrites(safeRoot)()
	rel, err := relInsideRoot(safeRoot, target)
	if err != nil || rel == "." {
		return 0, tenant.ErrPathEscape
	}
	return tenant.AtomicWriteReaderInRoot(safeRoot, rel, r, maxBytes, 0o644)
}

func (m *Manager) MakeDir(tc *tenant.Context, rootPath, relPath string) error {
	safeRoot, target, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, relPath)
	if err != nil {
		return err
	}
	defer m.LockWrites(safeRoot)()
	rel, err := relInsideRoot(safeRoot, target)
	if err != nil || rel == "." {
		return tenant.ErrPathEscape
	}
	root, err := openTenantRoot(safeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.MkdirAll(rel, 0o755)
}

func (m *Manager) DeletePath(tc *tenant.Context, rootPath, relPath string) error {
	safeRoot, target, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, relPath)
	if err != nil {
		return err
	}
	defer m.LockWrites(safeRoot)()
	rel, err := relInsideRoot(safeRoot, target)
	if err != nil || rel == "." {
		return errors.New("cannot delete workspace root")
	}
	root, err := openTenantRoot(safeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(rel)
}

// GitStatus inspects repository branch and working tree state inside the tenant sandbox.
func (m *Manager) GitStatus(ctx context.Context, tc *tenant.Context, rootPath string) (*GitStatus, error) {
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(safeRoot, ".git")); err != nil {
		return &GitStatus{IsRepo: false, Clean: true}, nil
	}
	st := &GitStatus{IsRepo: true, Clean: true}
	if b, err := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		st.Branch = strings.TrimSpace(b)
	}
	if oid, err := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--short", "HEAD"); err == nil {
		st.HeadOID = strings.TrimSpace(oid)
	}
	out, err := m.runGit(ctx, tc, safeRoot, nil, "status", "--porcelain=v1")
	if err != nil {
		return st, nil
	}
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		p := strings.TrimSpace(line[3:])
		st.Clean = false
		if x == '?' && y == '?' {
			st.Untrack = append(st.Untrack, GitFileItem{Path: p, Status: "untracked"})
			continue
		}
		if x != ' ' && x != '?' {
			st.Staged = append(st.Staged, GitFileItem{Path: p, Status: string(x)})
		}
		if y != ' ' && y != '?' {
			st.Modified = append(st.Modified, GitFileItem{Path: p, Status: string(y)})
		}
	}
	return st, nil
}

func (m *Manager) createTempIndexPath(tc *tenant.Context) (string, error) {
	tmpDir := ""
	if tc != nil && tc.RuntimeRoot != "" {
		tmpDir = filepath.Join(tc.RuntimeRoot, "tmp")
		_ = os.MkdirAll(tmpDir, 0o755)
	}
	f, err := os.CreateTemp(tmpDir, "imx-idx-*")
	if err != nil {
		return "", err
	}
	p := f.Name()
	_ = f.Close()
	_ = os.Remove(p)
	return p, nil
}

// InitGit initializes a Git repository inside rootPath if not already initialized.
func (m *Manager) InitGit(ctx context.Context, tc *tenant.Context, rootPath string) error {
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(safeRoot, ".git")); err == nil {
		return nil
	}
	if _, err := m.runGit(ctx, tc, safeRoot, nil, "init", "-q"); err != nil {
		return err
	}
	_ = tenant.WriteFileInRoot(safeRoot, filepath.Join(".git", "info", "exclude"), []byte("node_modules/\n.venv/\n__pycache__/\ndist/\ntarget/\n*.log\n"), 0o644)
	return nil
}

// isDisallowedSnapshotRoot guards against ever running git init / full-tree snapshot
// on overly broad host roots such as `/` or `$HOME`.
func isDisallowedSnapshotRoot(safeRoot string) bool {
	clean := filepath.Clean(safeRoot)
	resolved := clean
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		resolved = filepath.Clean(r)
	}
	for _, banned := range []string{"/", "/home", "/Users", "/root", "/tmp", "/var", "/etc", "/usr", "/opt"} {
		if clean == banned || resolved == banned {
			return true
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		homeClean := filepath.Clean(home)
		homeResolved := homeClean
		if r, err := filepath.EvalSymlinks(homeClean); err == nil {
			homeResolved = filepath.Clean(r)
		}
		if clean == homeClean || resolved == homeClean || clean == homeResolved || resolved == homeResolved {
			return true
		}
	}
	return false
}

// canAutoInitSnapshotRepo bounds automatic `git init` to reasonably sized non-repo workspaces
// so multi-GB data directories are never turned into giant loose-object repositories.
func canAutoInitSnapshotRepo(ctx context.Context, safeRoot string) bool {
	deadline := time.Now().Add(autoInitPreflightTimeout)
	var files int
	var totalBytes int64
	errTooLarge := errors.New("workspace exceeds auto-snapshot preflight budget")

	skipDirs := map[string]bool{
		".git": true, "node_modules": true, ".venv": true,
		".cache": true, "__pycache__": true, "dist": true, "target": true,
	}

	err := filepath.WalkDir(safeRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return errTooLarge
		}
		if path != safeRoot && d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		files++
		if files > maxAutoInitSnapshotFiles {
			return errTooLarge
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			totalBytes += info.Size()
			if totalBytes > maxAutoInitSnapshotBytes {
				return errTooLarge
			}
		}
		return nil
	})
	return err == nil
}

func copyFileIfExists(src, dst string) bool {
	in, err := os.Open(src)
	if err != nil {
		return false
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return false
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		return false
	}
	return true
}

func seedTempSnapshotIndex(safeRoot, tmpIdxPath string) {
	cachePath := filepath.Join(safeRoot, ".git", snapshotIndexCacheName)
	if copyFileIfExists(cachePath, tmpIdxPath) {
		return
	}
	realIdx := filepath.Join(safeRoot, ".git", "index")
	_ = copyFileIfExists(realIdx, tmpIdxPath)
}

func saveSnapshotIndexCache(safeRoot, tmpIdxPath string) {
	gitDir := filepath.Join(safeRoot, ".git")
	st, err := os.Stat(gitDir)
	if err != nil || !st.IsDir() {
		return
	}
	tmpCache, err := os.CreateTemp(gitDir, "imx-snap-idx-*")
	if err != nil {
		return
	}
	tmpCachePath := tmpCache.Name()
	_ = tmpCache.Close()
	if !copyFileIfExists(tmpIdxPath, tmpCachePath) {
		_ = os.Remove(tmpCachePath)
		return
	}
	if err := os.Rename(tmpCachePath, filepath.Join(gitDir, snapshotIndexCacheName)); err != nil {
		_ = os.Remove(tmpCachePath)
	}
}

func (m *Manager) ensureSnapshotRepo(ctx context.Context, tc *tenant.Context, rootPath string) (string, bool, string, error) {
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return "", false, "", err
	}
	if isDisallowedSnapshotRoot(safeRoot) {
		return "", false, "disallowed snapshot root", nil
	}
	if _, err := os.Stat(filepath.Join(safeRoot, ".git")); err != nil {
		if !canAutoInitSnapshotRepo(ctx, safeRoot) {
			return "", false, "workspace exceeds auto-snapshot preflight budget", nil
		}
		if _, initErr := m.runGit(ctx, tc, safeRoot, nil, "init", "-q"); initErr != nil {
			return "", false, "", fmt.Errorf("init snapshot repo: %w", initErr)
		}
		_ = tenant.WriteFileInRoot(safeRoot, filepath.Join(".git", "info", "exclude"), []byte("node_modules/\n.venv/\n.cache/\n__pycache__/\ndist/\ntarget/\n*.log\n"), 0o644)
	}
	return safeRoot, true, "", nil
}

func (m *Manager) captureTreeInRepo(ctx context.Context, tc *tenant.Context, safeRoot string) (string, error) {
	tmpIdxPath, err := m.createTempIndexPath(tc)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.Remove(tmpIdxPath)
		_ = os.Remove(tmpIdxPath + ".lock")
	}()
	seedTempSnapshotIndex(safeRoot, tmpIdxPath)

	idxEnv := map[string]string{"GIT_INDEX_FILE": tmpIdxPath}
	if _, err := m.runGit(ctx, tc, safeRoot, idxEnv, "add", "-A", "--", ".", ":(exclude)node_modules", ":(exclude).venv", ":(exclude).cache", ":(exclude)__pycache__", ":(exclude)dist", ":(exclude)target"); err != nil {
		return "", err
	}
	treeOID, err := m.runGit(ctx, tc, safeRoot, idxEnv, "write-tree")
	if err != nil {
		return "", err
	}
	saveSnapshotIndexCache(safeRoot, tmpIdxPath)
	return strings.TrimSpace(treeOID), nil
}

// CaptureTree captures only the Git tree OID of rootPath using a cached temporary index
// (2 fast commands, zero commits/refs/pruning), so unchanged turns skip snapshot commits completely.
func (m *Manager) CaptureTree(ctx context.Context, tc *tenant.Context, rootPath string) (*TreeSnapshot, error) {
	safeRoot, ok, _, err := m.ensureSnapshotRepo(ctx, tc, rootPath)
	if err != nil || !ok {
		return &TreeSnapshot{}, err
	}
	treeOID, err := m.captureTreeInRepo(ctx, tc, safeRoot)
	if err != nil {
		return &TreeSnapshot{}, err
	}
	return &TreeSnapshot{TreeOID: treeOID}, nil
}

// FinalizeTurnSnapshot compares two pre-captured tree OIDs and, ONLY when files changed,
// lists changed file names (without computing an unused full unified diff), materializes
// before/after commits pinned under refs/im-xiaoming/snapshots, and prunes old refs asynchronously.
func (m *Manager) FinalizeTurnSnapshot(ctx context.Context, tc *tenant.Context, rootPath, beforeTreeOID, afterTreeOID, beforeLabel, afterLabel string) (*TurnSnapshotResult, error) {
	beforeTreeOID = strings.TrimSpace(beforeTreeOID)
	afterTreeOID = strings.TrimSpace(afterTreeOID)
	if beforeTreeOID == "" || afterTreeOID == "" || beforeTreeOID == afterTreeOID {
		return nil, nil
	}
	if err := validateOID(beforeTreeOID); err != nil {
		return nil, err
	}
	if err := validateOID(afterTreeOID); err != nil {
		return nil, err
	}
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(safeRoot, ".git")); err != nil {
		return nil, nil
	}

	namesOut, err := m.runGit(ctx, tc, safeRoot, nil, "diff-tree", "-r", "--no-commit-id", "--name-only", "--end-of-options", beforeTreeOID, afterTreeOID)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, line := range strings.Split(strings.TrimSpace(namesOut), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			changed = append(changed, t)
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}

	branch, _ := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--abbrev-ref", "HEAD")
	headOID, _ := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--verify", "HEAD")
	headOID = strings.TrimSpace(headOID)

	commitEnv := map[string]string{
		"GIT_AUTHOR_NAME":     "im-xiaoming",
		"GIT_AUTHOR_EMAIL":    "snapshot@im-xiaoming.local",
		"GIT_COMMITTER_NAME":  "im-xiaoming",
		"GIT_COMMITTER_EMAIL": "snapshot@im-xiaoming.local",
	}
	createCommit := func(treeOID, label string) (string, error) {
		args := []string{"commit-tree", treeOID, "-m", "im-xiaoming-snapshot: " + label}
		if headOID != "" {
			args = append(args, "-p", headOID)
		}
		oid, err := m.runGit(ctx, tc, safeRoot, commitEnv, args...)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(oid), nil
	}

	beforeOID, err := createCommit(beforeTreeOID, beforeLabel)
	if err != nil {
		return nil, err
	}
	afterOID, err := createCommit(afterTreeOID, afterLabel)
	if err != nil {
		return nil, err
	}
	if err := validateOID(beforeOID); err != nil {
		return nil, fmt.Errorf("invalid before snapshot commit: %w", err)
	}
	if err := validateOID(afterOID); err != nil {
		return nil, fmt.Errorf("invalid after snapshot commit: %w", err)
	}

	nowNano := time.Now().UnixNano()
	refTx := fmt.Sprintf(
		"update refs/im-xiaoming/snapshots/%020d %s\nupdate refs/im-xiaoming/snapshots/%020d %s\n",
		nowNano, beforeOID, nowNano+1, afterOID,
	)
	if _, err := m.runGitWithStdin(ctx, tc, safeRoot, nil, refTx, "update-ref", "--stdin"); err != nil {
		return nil, fmt.Errorf("pin turn snapshot refs: %w", err)
	}
	m.pruneSnapshotRefsAsync(tc, safeRoot, maxSnapshotRefs)

	return &TurnSnapshotResult{
		BeforeOID:    beforeOID,
		AfterOID:     afterOID,
		Branch:       strings.TrimSpace(branch),
		ChangedFiles: changed,
	}, nil
}

// CaptureSnapshot creates an immutable Git tree/commit object under refs/im-xiaoming/snapshots
// without mutating the user's HEAD, current branch, or index.
func (m *Manager) CaptureSnapshot(ctx context.Context, tc *tenant.Context, rootPath, label string) (*SnapshotResult, error) {
	safeRoot, ok, skipReason, err := m.ensureSnapshotRepo(ctx, tc, rootPath)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &SnapshotResult{Skipped: true, SkipReason: skipReason}, nil
	}
	branch, _ := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--abbrev-ref", "HEAD")

	treeOID, err := m.captureTreeInRepo(ctx, tc, safeRoot)
	if err != nil {
		return nil, fmt.Errorf("capture snapshot tree: %w", err)
	}

	commitArgs := []string{"commit-tree", treeOID, "-m", "im-xiaoming-snapshot: " + label}
	if headOID, err := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--verify", "HEAD"); err == nil && strings.TrimSpace(headOID) != "" {
		commitArgs = append(commitArgs, "-p", strings.TrimSpace(headOID))
	}
	commitEnv := map[string]string{
		"GIT_AUTHOR_NAME":     "im-xiaoming",
		"GIT_AUTHOR_EMAIL":    "snapshot@im-xiaoming.local",
		"GIT_COMMITTER_NAME":  "im-xiaoming",
		"GIT_COMMITTER_EMAIL": "snapshot@im-xiaoming.local",
	}
	commitOID, err := m.runGit(ctx, tc, safeRoot, commitEnv, commitArgs...)
	if err != nil {
		return nil, fmt.Errorf("create snapshot commit: %w", err)
	}
	commitOID = strings.TrimSpace(commitOID)
	if err := validateOID(commitOID); err != nil {
		return nil, fmt.Errorf("create snapshot commit: %w", err)
	}
	ref := fmt.Sprintf("refs/im-xiaoming/snapshots/%020d", time.Now().UnixNano())
	if _, err := m.runGit(ctx, tc, safeRoot, nil, "update-ref", ref, commitOID); err != nil {
		return nil, fmt.Errorf("pin snapshot ref: %w", err)
	}
	m.pruneSnapshotRefsAsync(tc, safeRoot, maxSnapshotRefs)

	return &SnapshotResult{OID: commitOID, Branch: strings.TrimSpace(branch)}, nil
}

func (m *Manager) pruneSnapshotRefsAsync(tc *tenant.Context, safeRoot string, keep int) {
	m.pruneMu.Lock()
	if m.pruningByRoot[safeRoot] {
		m.pruneMu.Unlock()
		return
	}
	m.pruningByRoot[safeRoot] = true
	m.pruneMu.Unlock()

	go func() {
		defer func() {
			m.pruneMu.Lock()
			delete(m.pruningByRoot, safeRoot)
			m.pruneMu.Unlock()
		}()
		pruneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.pruneSnapshotRefs(pruneCtx, tc, safeRoot, keep)
	}()
}

func (m *Manager) pruneSnapshotRefs(ctx context.Context, tc *tenant.Context, safeRoot string, keep int) {
	out, err := m.runGit(ctx, tc, safeRoot, nil, "for-each-ref", "--format=%(refname)", "--sort=refname", "refs/im-xiaoming/snapshots")
	if err != nil {
		return
	}
	var refs []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			refs = append(refs, t)
		}
	}
	if len(refs) <= keep {
		return
	}
	for _, oldRef := range refs[:len(refs)-keep] {
		_, _ = m.runGit(ctx, tc, safeRoot, nil, "update-ref", "-d", oldRef)
	}
}

// DiffSnapshots returns changed file paths and unified diff between two validated snapshot OIDs,
// or working-tree diff when both OIDs are empty.
func (m *Manager) DiffSnapshots(ctx context.Context, tc *tenant.Context, rootPath, fromOID, toOID string) ([]string, string, error) {
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return nil, "", err
	}
	if fromOID != "" || toOID != "" {
		if err := validateOID(fromOID); err != nil {
			return nil, "", err
		}
		if err := validateOID(toOID); err != nil {
			return nil, "", err
		}
	}
	if _, err := os.Stat(filepath.Join(safeRoot, ".git")); err != nil {
		return nil, "", nil
	}
	var namesOut, diffOut string
	if fromOID != "" && toOID != "" {
		namesOut, err = m.runGit(ctx, tc, safeRoot, nil, "diff", "--no-ext-diff", "--name-only", "--end-of-options", fromOID, toOID)
		if err != nil {
			return nil, "", err
		}
		diffOut, err = m.runGit(ctx, tc, safeRoot, nil, "diff", "--no-ext-diff", "--no-color", "--end-of-options", fromOID, toOID)
		if err != nil {
			return nil, "", err
		}
	} else {
		namesOut, _ = m.runGit(ctx, tc, safeRoot, nil, "diff", "--no-ext-diff", "--name-only")
		diffOut, _ = m.runGit(ctx, tc, safeRoot, nil, "diff", "--no-ext-diff", "--no-color")
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(namesOut), "\n") {
		if strings.TrimSpace(line) != "" {
			files = append(files, strings.TrimSpace(line))
		}
	}
	return files, diffOut, nil
}

// RestoreSnapshot rolls the working tree back to targetOID cleanly,
// including removing files created after targetOID, without touching the real git index.
func (m *Manager) RestoreSnapshot(ctx context.Context, tc *tenant.Context, rootPath, targetOID string) error {
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return err
	}
	defer m.LockWrites(safeRoot)()
	if err := validateOID(strings.TrimSpace(targetOID)); err != nil {
		return err
	}
	if _, err := m.runGit(ctx, tc, safeRoot, nil, "cat-file", "-e", "--end-of-options", targetOID+"^{tree}"); err != nil {
		return fmt.Errorf("invalid snapshot oid %s: %w", targetOID, err)
	}
	tmpIdxPath, err := m.createTempIndexPath(tc)
	if err != nil {
		return err
	}
	defer func() {
		_ = os.Remove(tmpIdxPath)
		_ = os.Remove(tmpIdxPath + ".lock")
	}()

	idxEnv := map[string]string{"GIT_INDEX_FILE": tmpIdxPath}
	if _, err := m.runGit(ctx, tc, safeRoot, idxEnv, "add", "-A", "--", ".", ":(exclude)node_modules", ":(exclude).venv", ":(exclude).cache", ":(exclude)__pycache__", ":(exclude)dist", ":(exclude)target"); err != nil {
		return fmt.Errorf("index workspace before restore %s: %w", targetOID, err)
	}
	if _, err := m.runGit(ctx, tc, safeRoot, idxEnv, "read-tree", "--reset", "-u", "--end-of-options", targetOID); err != nil {
		return fmt.Errorf("restore snapshot %s: %w", targetOID, err)
	}
	return nil
}

func (m *Manager) GitCommit(ctx context.Context, tc *tenant.Context, rootPath, message string, files []string) (string, error) {
	safeRoot, _, err := m.policy.AuthorizeWorkspacePath(tc, rootPath, "")
	if err != nil {
		return "", err
	}
	defer m.LockWrites(safeRoot)()
	if strings.TrimSpace(message) == "" {
		return "", errors.New("commit message is required")
	}
	if len(files) == 0 {
		if _, err := m.runGit(ctx, tc, safeRoot, nil, "add", "-A"); err != nil {
			return "", err
		}
	} else {
		args := append([]string{"add", "--"}, files...)
		if _, err := m.runGit(ctx, tc, safeRoot, nil, args...); err != nil {
			return "", err
		}
	}
	env := map[string]string{
		"GIT_AUTHOR_NAME":     tc.DisplayName,
		"GIT_AUTHOR_EMAIL":    tc.Username + "@im-xiaoming.local",
		"GIT_COMMITTER_NAME":  tc.DisplayName,
		"GIT_COMMITTER_EMAIL": tc.Username + "@im-xiaoming.local",
	}
	if _, err := m.runGit(ctx, tc, safeRoot, env, "commit", "--no-verify", "-m", message); err != nil {
		return "", err
	}
	oid, _ := m.runGit(ctx, tc, safeRoot, nil, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(oid), nil
}

// runGit executes git strictly through sandbox.Engine with scrubbed env and code-execution hooks disabled.
func (m *Manager) runGit(ctx context.Context, tc *tenant.Context, dir string, extraEnv map[string]string, args ...string) (string, error) {
	return m.runGitWithStdin(ctx, tc, dir, extraEnv, "", args...)
}

func (m *Manager) setGitExecFn(fn func(ctx context.Context, tc *tenant.Context, dir string, extraEnv map[string]string, stdin string, args ...string) (string, error)) {
	m.gitExecMu.Lock()
	m.gitExecFn = fn
	m.gitExecMu.Unlock()
}

func (m *Manager) runGitWithStdin(ctx context.Context, tc *tenant.Context, dir string, extraEnv map[string]string, stdin string, args ...string) (string, error) {
	m.gitExecMu.RLock()
	fn := m.gitExecFn
	m.gitExecMu.RUnlock()
	if fn != nil {
		return fn(ctx, tc, dir, extraEnv, stdin, args...)
	}
	return m.execGit(ctx, tc, dir, extraEnv, stdin, args...)
}

func (m *Manager) execGit(ctx context.Context, tc *tenant.Context, dir string, extraEnv map[string]string, stdin string, args ...string) (string, error) {
	env := map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_TERMINAL_PROMPT": "0",
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	fullArgs := make([]string, 0, len(lockedGitFlags)+len(args))
	fullArgs = append(fullArgs, lockedGitFlags...)
	fullArgs = append(fullArgs, args...)

	spec, err := m.sandbox.WrapCommand(tc, dir, "git", fullArgs, env)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(errBuf.String()))
	}
	return out.String(), nil
}
