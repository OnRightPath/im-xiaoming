package privacyfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/privacy"
)

func mountOrSkip(t *testing.T, opts MountOptions) *Mount {
	t.Helper()
	if !IsAvailable() {
		t.Skip("FUSE unavailable on host")
	}
	mnt, err := NewMount(opts)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "Operation not permitted") || strings.Contains(msg, "fusermount exited with code") {
			t.Skipf("FUSE mount not permitted in current environment: %v", err)
		}
		require.NoError(t, err)
	}
	return mnt
}

func TestPrivacyFS_TransparentMaskReadUnmaskWriteAndBwrapOverlay(t *testing.T) {
	if !IsAvailable() {
		t.Skip("FUSE unavailable on host")
	}

	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	vaultDir := t.TempDir()

	// Seed real disk with sensitive Chinese PII & secrets.
	realDoc := filepath.Join(wsDir, "profile.md")
	realContent := "申请人：张伟\n手机：13812345678\n邮箱：zhangwei@example.com\n身份证：11010519491231002X\n"
	require.NoError(t, os.WriteFile(realDoc, []byte(realContent), 0o644))

	// Seed a binary file and a .git file that must pass through untouched.
	binPath := filepath.Join(wsDir, "blob.bin")
	binPayload := []byte{0x00, 0x01, 0x02, 0xff, '1', '3', '8', '1', '2', '3', '4', '5', '6', '7', '8'}
	require.NoError(t, os.WriteFile(binPath, binPayload, 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(wsDir, ".git"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))

	// Use deterministic fallback guard (fast, zero external dependency).
	guard := privacy.NewGuard(privacy.Config{
		Enabled:  true,
		Endpoint: "http://127.0.0.1:1",
		VaultDir: vaultDir,
	})
	defer guard.Close()

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    1,
		ThreadID:  "th-fuse-1",
	})
	defer func() {
		require.NoError(t, mnt.Close())
	}()

	// 1. Reading through FUSE returns masked placeholders (even though real disk has raw PII).
	agentViewBytes, err := os.ReadFile(filepath.Join(mnt.MountPoint(), "profile.md"))
	require.NoError(t, err)
	agentView := string(agentViewBytes)
	require.NotContains(t, agentView, "张伟")
	require.NotContains(t, agentView, "13812345678")
	require.NotContains(t, agentView, "zhangwei@example.com")
	require.NotContains(t, agentView, "11010519491231002X")
	require.Contains(t, agentView, "[[PERSON_1]]")
	require.Contains(t, agentView, "[[PHONE_1]]")
	require.Contains(t, agentView, "[[EMAIL_1]]")
	require.Contains(t, agentView, "[[ID_CARD_1]]")

	// 2. Writing a new report via FUSE using placeholders automatically unmasks to real disk!
	reportInFUSE := filepath.Join(mnt.MountPoint(), "report.md")
	require.NoError(t, os.WriteFile(reportInFUSE, []byte("审核通过：[[PERSON_1]]（联系 [[PHONE_1]] / [[EMAIL_1]]）\n"), 0o644))

	realReportBytes, err := os.ReadFile(filepath.Join(wsDir, "report.md"))
	require.NoError(t, err)
	require.Equal(t, "审核通过：张伟（联系 13812345678 / zhangwei@example.com）\n", string(realReportBytes))

	// 3. Agent re-reading its own written report still sees consistent placeholders (self-consistent view!).
	agentReRead, err := os.ReadFile(reportInFUSE)
	require.NoError(t, err)
	require.Equal(t, "审核通过：[[PERSON_1]]（联系 [[PHONE_1]] / [[EMAIL_1]]）\n", string(agentReRead))

	// 4. Atomic write-then-rename (like sed -i / editors) unmasks cleanly to real disk.
	tmpInFUSE := filepath.Join(mnt.MountPoint(), "atomic.tmp")
	require.NoError(t, os.WriteFile(tmpInFUSE, []byte("致 [[PERSON_1]]：证件 [[ID_CARD_1]] 已核验。\n"), 0o644))
	require.NoError(t, os.Rename(tmpInFUSE, filepath.Join(mnt.MountPoint(), "atomic.txt")))
	realAtomic, err := os.ReadFile(filepath.Join(wsDir, "atomic.txt"))
	require.NoError(t, err)
	require.Equal(t, "致 张伟：证件 11010519491231002X 已核验。\n", string(realAtomic))

	// 5. Binary & .git files pass through bit-for-bit untouched.
	gotBin, err := os.ReadFile(filepath.Join(mnt.MountPoint(), "blob.bin"))
	require.NoError(t, err)
	require.True(t, bytes.Equal(binPayload, gotBin))
	gotGit, err := os.ReadFile(filepath.Join(mnt.MountPoint(), ".git", "HEAD"))
	require.NoError(t, err)
	require.Equal(t, "ref: refs/heads/main\n", string(gotGit))

	// 6. Verify bwrap --dev-bind / / --bind <fuse> <wsDir> overlay works identically at the REAL path!
	if bwrapBin, err := exec.LookPath("bwrap"); err == nil {
		out, err := exec.CommandContext(context.Background(), bwrapBin,
			"--die-with-parent",
			"--dev-bind", "/", "/",
			"--bind", mnt.MountPoint(), wsDir,
			"--chdir", wsDir,
			"--", "/bin/sh", "-c",
			`cat profile.md && printf '确认函：[[PERSON_1]] [[PHONE_1]]\n' > bwrap_out.md`,
		).CombinedOutput()
		require.NoError(t, err, "bwrap overlay failed: %s", string(out))
		require.Contains(t, string(out), "[[PERSON_1]]")
		require.NotContains(t, string(out), "张伟")

		realBwrapOut, err := os.ReadFile(filepath.Join(wsDir, "bwrap_out.md"))
		require.NoError(t, err)
		require.Equal(t, "确认函：张伟 13812345678\n", string(realBwrapOut))
	}
}

func TestPrivacyFS_ZeroRemoteNERAndIncrementalVaultCacheRefresh(t *testing.T) {
	if !IsAvailable() {
		t.Skip("FUSE unavailable on host")
	}

	var remoteCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"masked":"","context":{},"entities":[]}`))
	}))
	defer srv.Close()

	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	docPath := filepath.Join(wsDir, "notes.txt")
	require.NoError(t, os.WriteFile(docPath, []byte("Project lead: Alice Wonderland, phone 13800138000\n"), 0o644))

	guard := privacy.NewGuard(privacy.Config{
		Enabled:  true,
		Endpoint: srv.URL,
	})
	defer guard.Close()

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    2,
		ThreadID:  "th-fuse-fast",
	})
	defer func() {
		require.NoError(t, mnt.Close())
	}()

	// First read masks deterministic phone with ZERO remote NER HTTP calls.
	view1, err := os.ReadFile(filepath.Join(mnt.MountPoint(), "notes.txt"))
	require.NoError(t, err)
	require.Contains(t, string(view1), "[[PHONE_1]]")
	require.Contains(t, string(view1), "Alice Wonderland")
	require.Equal(t, int32(0), remoteCalls.Load())

	// Register a new entity into the same thread's vault (simulating a subsequent prompt NER discovery).
	// Re-reading the unchanged file must incrementally mask the newly known entity using cached content.
	_, _, err = guard.MaskTextFast(context.Background(), 2, "th-fuse-fast", "联系人：王芳")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "doc2.txt"), []byte("通知王芳查收\n"), 0o644))
	view2, err := os.ReadFile(filepath.Join(mnt.MountPoint(), "doc2.txt"))
	require.NoError(t, err)
	require.NotContains(t, string(view2), "王芳")
	require.Contains(t, string(view2), "[[PERSON_1]]")

	// Re-reading notes.txt after vaultVer changed still works cleanly with zero remote calls.
	view1Again, err := os.ReadFile(filepath.Join(mnt.MountPoint(), "notes.txt"))
	require.NoError(t, err)
	require.Equal(t, string(view1), string(view1Again))
	require.Equal(t, int32(0), remoteCalls.Load())
}

func TestPrivacyFSCfg_LRUCacheAndIncrementalVaultUpdate(t *testing.T) {
	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	cfg := &privacyFSCfg{
		sourceDir: t.TempDir(),
		guard:     guard,
		userID:    9,
		threadID:  "th-lru",
	}

	mt := syscall.Timespec{Sec: 1000, Nsec: 5}
	// Populate cache beyond maxCacheEntries and verify LRU retains recently accessed keys instead of clearing all.
	cfg.putCachedRead("/hot.txt", 12, mt, 1, []byte("hot content"))
	for i := 0; i < maxCacheEntries+10; i++ {
		if i%50 == 0 {
			// Touch /hot.txt so LRU keeps it near front.
			got, ver, ok := cfg.getCachedRead("/hot.txt", 12, mt, 1)
			require.True(t, ok)
			require.Equal(t, uint64(1), ver)
			require.Equal(t, "hot content", string(got))
		}
		p := fmt.Sprintf("/f-%d.txt", i)
		cfg.putCachedRead(p, 10, mt, 1, []byte("0123456789"))
	}
	require.LessOrEqual(t, len(cfg.cache), maxCacheEntries)
	_, _, hotOK := cfg.getCachedRead("/hot.txt", 12, mt, 1)
	require.True(t, hotOK, "LRU cache must keep hot entry instead of wiping entire table")

	// Incremental vault update: cached entry returns stale vaultVer instead of missing on vault bump.
	_, _, err := guard.MaskTextFast(context.Background(), 9, "th-lru", "联系人：张伟")
	require.NoError(t, err)
	v2 := guard.VaultVersion(9, "th-lru")
	require.Greater(t, v2, uint64(0))

	cfg.putCachedRead("/doc.md", 20, mt, 0, []byte("请发给张伟审核"))
	cached, cachedVer, ok := cfg.getCachedRead("/doc.md", 20, mt, v2)
	require.True(t, ok, "vault version bump must not drop unchanged file from cache")
	require.Equal(t, uint64(0), cachedVer)

	updated, changed := guard.ApplyKnownOnly(9, "th-lru", string(cached))
	require.Equal(t, 1, changed)
	require.Equal(t, "请发给[[PERSON_1]]审核", updated)
}

// [T-07] Concurrent append handles must both survive regardless of flush order.
func TestPrivacyFS_ConcurrentAppendHandlesPreserveBothWrites(t *testing.T) {
	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	// Seed vault with PII.
	_, _, err := guard.MaskTextFast(context.Background(), 10, "th-append", "联系人：张伟，手机：13812345678")
	require.NoError(t, err)

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    10,
		ThreadID:  "th-append",
	})
	defer func() { require.NoError(t, mnt.Close()) }()

	for _, reverseClose := range []bool{false, true} {
		name := fmt.Sprintf("log-%v.txt", reverseClose)
		realPath := filepath.Join(wsDir, name)
		fusePath := filepath.Join(mnt.MountPoint(), name)
		require.NoError(t, os.WriteFile(realPath, []byte("base\n"), 0o644))

		// Open BOTH append handles before either writes.
		fA, err := os.OpenFile(fusePath, os.O_WRONLY|os.O_APPEND, 0o644)
		require.NoError(t, err)
		fB, err := os.OpenFile(fusePath, os.O_WRONLY|os.O_APPEND, 0o644)
		require.NoError(t, err)

		_, err = fA.WriteString("A:[[PERSON_1]]\n")
		require.NoError(t, err)
		_, err = fB.WriteString("B:[[PHONE_1]]\n")
		require.NoError(t, err)

		if reverseClose {
			require.NoError(t, fB.Close())
			require.NoError(t, fA.Close())
		} else {
			require.NoError(t, fA.Close())
			require.NoError(t, fB.Close())
		}

		got, err := os.ReadFile(realPath)
		require.NoError(t, err)
		content := string(got)
		require.Equal(t, 1, strings.Count(content, "base\n"), "base line missing or duplicated: %q", content)
		require.Equal(t, 1, strings.Count(content, "A:张伟\n"), "handle A append lost: %q", content)
		require.Equal(t, 1, strings.Count(content, "B:13812345678\n"), "handle B append lost: %q", content)
	}
}

// [T-08] Flushing a renamed open handle must write to the renamed inode and never recreate/clobber old path.
func TestPrivacyFS_RenameAndReplacementWhileHandleOpen(t *testing.T) {
	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	_, _, err := guard.MaskTextFast(context.Background(), 11, "th-rename", "申请人：张伟")
	require.NoError(t, err)

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    11,
		ThreadID:  "th-rename",
	})
	defer func() { require.NoError(t, mnt.Close()) }()

	// Case 1: write -> rename -> close (without replacement) must NOT recreate old pathname.
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "notes.txt"), []byte("old\n"), 0o644))
	f1, err := os.OpenFile(filepath.Join(mnt.MountPoint(), "notes.txt"), os.O_RDWR, 0o644)
	require.NoError(t, err)
	require.NoError(t, f1.Truncate(0))
	_, err = f1.WriteAt([]byte("updated [[PERSON_1]]\n"), 0)
	require.NoError(t, err)
	require.NoError(t, os.Rename(filepath.Join(mnt.MountPoint(), "notes.txt"), filepath.Join(mnt.MountPoint(), "archive.txt")))
	require.NoError(t, f1.Close())

	_, statErr := os.Stat(filepath.Join(wsDir, "notes.txt"))
	require.True(t, errors.Is(statErr, os.ErrNotExist), "closing renamed handle must not recreate old path")
	archBytes, err := os.ReadFile(filepath.Join(wsDir, "archive.txt"))
	require.NoError(t, err)
	require.Equal(t, "updated 张伟\n", string(archBytes))

	// Case 2: open -> write -> rename -> create replacement at old path -> close original handle.
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "doc.txt"), []byte("v1\n"), 0o644))
	f2, err := os.OpenFile(filepath.Join(mnt.MountPoint(), "doc.txt"), os.O_RDWR, 0o644)
	require.NoError(t, err)
	require.NoError(t, f2.Truncate(0))
	_, err = f2.WriteAt([]byte("renamed-body [[PERSON_1]]\n"), 0)
	require.NoError(t, err)
	require.NoError(t, os.Rename(filepath.Join(mnt.MountPoint(), "doc.txt"), filepath.Join(mnt.MountPoint(), "doc_moved.txt")))
	require.NoError(t, os.WriteFile(filepath.Join(mnt.MountPoint(), "doc.txt"), []byte("replacement content\n"), 0o644))
	require.NoError(t, f2.Close())

	movedBytes, err := os.ReadFile(filepath.Join(wsDir, "doc_moved.txt"))
	require.NoError(t, err)
	require.Equal(t, "renamed-body 张伟\n", string(movedBytes))
	replBytes, err := os.ReadFile(filepath.Join(wsDir, "doc.txt"))
	require.NoError(t, err)
	require.Equal(t, "replacement content\n", string(replBytes))
}

// [T-09] Disabling Privacy Guard while a masked file handle is active must still restore placeholders on flush.
func TestPrivacyFS_DisableGuardMidEditStillUnmasks(t *testing.T) {
	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	realPath := filepath.Join(wsDir, "contract.md")
	require.NoError(t, os.WriteFile(realPath, []byte("申请人：张伟\n电话：13812345678\n状态：草稿\n"), 0o644))

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    12,
		ThreadID:  "th-disable-mid",
	})
	defer func() { require.NoError(t, mnt.Close()) }()

	fusePath := filepath.Join(mnt.MountPoint(), "contract.md")
	f, err := os.OpenFile(fusePath, os.O_RDWR, 0o644)
	require.NoError(t, err)
	defer f.Close()
	maskedRaw, err := io.ReadAll(f)
	require.NoError(t, err)
	maskedStr := string(maskedRaw)
	require.Contains(t, maskedStr, "[[PERSON_1]]")
	require.Contains(t, maskedStr, "[[PHONE_1]]")

	edited := strings.ReplaceAll(maskedStr, "草稿", "已签")
	require.NoError(t, f.Truncate(0))
	_, err = f.WriteAt([]byte(edited), 0)
	require.NoError(t, err)

	// Administrator disables Privacy Guard globally before handle flushes/closes.
	guard.SetEnabled(false)
	require.NoError(t, f.Close())

	finalDisk, err := os.ReadFile(realPath)
	require.NoError(t, err)
	require.Equal(t, "申请人：张伟\n电话：13812345678\n状态：已签\n", string(finalDisk))
	require.NotContains(t, string(finalDisk), "[[")
}

// [T-16] Amortized buffer growth and strict buffered write/truncate size bounds.
func TestPrivacyFS_WriteCapAndAmortizedBufferGrowth(t *testing.T) {
	// 1. Unit test amortized growth: 2048 increments of 1 KiB must trigger O(log N) reallocations.
	var buf []byte
	reallocs := 0
	prevCap := 0
	for i := 1; i <= 2048; i++ {
		var errno syscall.Errno
		buf, errno = growBuffer(buf, i*1024, maxInterceptFileBytes)
		require.Equal(t, syscall.Errno(0), errno)
		if cap(buf) != prevCap {
			reallocs++
			prevCap = cap(buf)
		}
	}
	require.LessOrEqual(t, reallocs, 16, "expected amortized exponential growth, got %d reallocs", reallocs)
	require.LessOrEqual(t, cap(buf), maxInterceptFileBytes)

	_, errno := growBuffer(buf, maxInterceptFileBytes+1, maxInterceptFileBytes)
	require.Equal(t, syscall.EFBIG, errno)

	// 2. Live FUSE test: writing/truncating past maxInterceptFileBytes returns EFBIG.
	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    13,
		ThreadID:  "th-cap",
	})
	defer func() { require.NoError(t, mnt.Close()) }()

	fusePath := filepath.Join(mnt.MountPoint(), "big.txt")
	f, err := os.OpenFile(fusePath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	require.NoError(t, err)
	defer f.Close()

	// Oversized truncate must fail cleanly with EFBIG.
	err = f.Truncate(maxInterceptFileBytes + 4096)
	require.ErrorIs(t, err, syscall.EFBIG)

	// Incremental writes up to the limit succeed; exceeding it returns EFBIG.
	chunk := bytes.Repeat([]byte("a"), 64*1024)
	for written := 0; written < maxInterceptFileBytes; written += len(chunk) {
		_, wErr := f.Write(chunk)
		require.NoError(t, wErr)
	}
	_, overErr := f.Write([]byte("overflow"))
	require.ErrorIs(t, overErr, syscall.EFBIG)
}

// [T-17] Fsync must perform a real backing-file sync and propagate sync errors.
func TestPrivacyFS_FsyncPerformsBackingSyncAndPropagatesError(t *testing.T) {
	wsDir := t.TempDir()
	mountRoot := t.TempDir()
	guard := privacy.NewGuard(privacy.Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	defer guard.Close()

	mnt := mountOrSkip(t, MountOptions{
		SourceDir: wsDir,
		MountRoot: mountRoot,
		Guard:     guard,
		UserID:    14,
		ThreadID:  "th-fsync",
	})
	defer func() { require.NoError(t, mnt.Close()) }()

	var syncCalls atomic.Int32
	var failSync atomic.Bool
	mnt.cfg.syncFile = func(f *os.File) error {
		syncCalls.Add(1)
		if failSync.Load() {
			return syscall.EIO
		}
		return f.Sync()
	}

	fusePath := filepath.Join(mnt.MountPoint(), "durable.txt")
	f, err := os.OpenFile(fusePath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	require.NoError(t, err)
	defer f.Close()

	_, err = f.WriteString("hello durable\n")
	require.NoError(t, err)
	require.NoError(t, f.Sync())
	require.Equal(t, int32(1), syncCalls.Load())

	// Even when handle is already clean (not dirty), Fsync must still sync and propagate errors.
	failSync.Store(true)
	err = f.Sync()
	require.ErrorIs(t, err, syscall.EIO)
	require.Equal(t, int32(2), syncCalls.Load())
}

// Exercise go-fuse node methods directly, including on hosts without /dev/fuse.
func TestCreateSharesDirtyBufferAndPreservesExistingFile(t *testing.T) {
	dir := t.TempDir()
	g := privacy.NewGuard(privacy.Config{})
	defer g.Close()
	root := &fs.LoopbackRoot{Path: dir}
	n := &privacyNode{LoopbackNode: &fs.LoopbackNode{RootData: root}, cfg: &privacyFSCfg{sourceDir: dir, guard: g, userID: 1, threadID: "th"}}
	root.RootNode = n
	fs.NewNodeFS(n, &fs.Options{})
	ctx := context.Background()
	create := func(name string, flags uint32) *privacyFileHandle {
		t.Helper()
		var out fuse.EntryOut
		child, fh, _, errno := n.Create(ctx, name, flags, 0600, &out)
		require.Zero(t, errno)
		n.AddChild(name, child, true)
		h := fh.(*privacyFileHandle)
		t.Cleanup(func() { require.Zero(t, h.Release(ctx)) })
		return h
	}
	h1 := create("new.txt", syscall.O_RDWR)
	_, errno := h1.Write(ctx, []byte("first"), 0)
	require.Zero(t, errno)
	h2 := create("new.txt", syscall.O_WRONLY|syscall.O_APPEND)
	_, errno = h2.Write(ctx, []byte(" second"), 0)
	require.Zero(t, errno)
	require.Zero(t, h2.Flush(ctx))
	raw, err := os.ReadFile(filepath.Join(dir, "new.txt"))
	require.NoError(t, err)
	require.Equal(t, "first second", string(raw))

	path := filepath.Join(dir, "old.txt")
	require.NoError(t, os.WriteFile(path, []byte("before"), 0600))
	h3 := create("old.txt", syscall.O_WRONLY|syscall.O_APPEND)
	_, errno = h3.Write(ctx, []byte(" after"), 0)
	require.Zero(t, errno)
	require.Zero(t, h3.Flush(ctx))
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "before after", string(raw))
	h4 := create("old.txt", syscall.O_TRUNC|syscall.O_RDWR)
	_, errno = h4.Write(ctx, []byte("new"), 0)
	require.Zero(t, errno)
	require.Zero(t, h4.Flush(ctx))
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", string(raw))
}

func TestFailedWriteDoesNotPretruncateBackingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doc")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0600))
	// An append-only os.File rejects WriteAt while Truncate would succeed.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	require.NoError(t, err)
	defer f.Close()
	h := &privacyFileHandle{writable: true, backing: f, inoState: &inodeState{dirty: true, buf: []byte{0, 1, 2}}}
	require.NotZero(t, h.Flush(context.Background()))
	require.True(t, h.inoState.dirty)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "original", string(raw))
}
