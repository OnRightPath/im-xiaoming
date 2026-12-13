package privacyfs

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"im-xiaoming/internal/kernel/privacy"
)

const (
	maxInterceptFileBytes = 4 << 20 // 4 MiB; larger files pass through untouched
	maxCacheEntryBytes    = 512 << 10
	maxCacheEntries       = 512
	maxCacheTotalBytes    = 32 << 20 // 32 MiB bounded LRU cache per mount
)

// MountOptions configures a transparent FUSE privacy view over SourceDir.
type MountOptions struct {
	SourceDir    string
	MountRoot    string
	Guard        *privacy.Guard
	UserID       int64
	ThreadID     string
	UseRemoteNER bool // Default false: use local deterministic + vault fast path on FUSE file reads
}

// Mount represents an active FUSE transparent privacy mount.
type Mount struct {
	sourceDir  string
	mountPoint string
	server     *fuse.Server
	cfg        *privacyFSCfg
	closeOnce  sync.Once
}

func (m *Mount) SourceDir() string  { return m.sourceDir }
func (m *Mount) MountPoint() string { return m.mountPoint }

// Close unmounts the FUSE view and cleans up the mountpoint directory.
func (m *Mount) Close() error {
	if m == nil {
		return nil
	}
	var err error
	m.closeOnce.Do(func() {
		if m.server != nil {
			err = m.server.Unmount()
			if err != nil {
				// Fallback to lazy user-space unmount if a child process is still exiting.
				_ = lazyUnmount(m.mountPoint)
			}
		}
		if m.mountPoint != "" {
			_ = os.Remove(m.mountPoint)
		}
	})
	return err
}

// IsAvailable reports whether unprivileged FUSE mounts can be created on this host.
func IsAvailable() bool {
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	if _, err := exec.LookPath("fusermount3"); err == nil {
		return true
	}
	_, err = exec.LookPath("fusermount")
	return err == nil
}

// IsSafeSourceDir verifies that SourceDir is a scoped workspace directory and never
// "/", $HOME, or a parent containing host credentials (~/.gemini, ~/.codex, ~/.im-xiaoming).
func IsSafeSourceDir(sourceDir string) bool {
	abs, err := filepath.Abs(strings.TrimSpace(sourceDir))
	if err != nil || abs == "" || abs == "/" {
		return false
	}
	if realAbs, err := filepath.EvalSymlinks(abs); err == nil {
		abs = realAbs
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		if realHome, err := filepath.EvalSymlinks(home); err == nil {
			home = realHome
		}
		if abs == home || strings.HasPrefix(home+string(filepath.Separator), abs+string(filepath.Separator)) {
			return false
		}
		// Never mount over host auth/config directories.
		for _, forbidden := range []string{".codex", ".gemini", ".claude", ".kimi-code", ".ssh", ".config", ".im-xiaoming"} {
			fPath := filepath.Join(home, forbidden)
			if abs == fPath {
				return false
			}
		}
	}
	return true
}

// CleanupStaleMounts unmounts and removes any leftover mountpoints under mountRoot
// from previous crashes or OOM kills.
func CleanupStaleMounts(mountRoot string) {
	if strings.TrimSpace(mountRoot) == "" {
		return
	}
	entries, err := os.ReadDir(mountRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		p := filepath.Join(mountRoot, e.Name())
		_ = lazyUnmount(p)
		_ = os.Remove(p)
	}
}

func lazyUnmount(mountPoint string) error {
	if bin, err := exec.LookPath("fusermount3"); err == nil {
		if err := exec.Command(bin, "-uz", mountPoint).Run(); err == nil {
			return nil
		}
	}
	if bin, err := exec.LookPath("fusermount"); err == nil {
		return exec.Command(bin, "-uz", mountPoint).Run()
	}
	return errors.New("fusermount not found")
}

// NewMount starts a transparent FUSE privacy overlay over opts.SourceDir.
func NewMount(opts MountOptions) (*Mount, error) {
	if opts.Guard == nil || !opts.Guard.Enabled() {
		return nil, errors.New("privacy guard disabled")
	}
	src, err := filepath.Abs(strings.TrimSpace(opts.SourceDir))
	if err != nil {
		return nil, err
	}
	if !IsSafeSourceDir(src) {
		return nil, fmt.Errorf("refusing to mount privacyfs over unsafe directory: %s", src)
	}
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("source dir unavailable: %s", src)
	}
	if !IsAvailable() {
		return nil, errors.New("FUSE unavailable (/dev/fuse or fusermount3 missing)")
	}
	mountRoot := strings.TrimSpace(opts.MountRoot)
	if mountRoot == "" {
		mountRoot = filepath.Join(os.TempDir(), "im-xiaoming-privacyfs")
	}
	if err := os.MkdirAll(mountRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create privacyfs mount root: %w", err)
	}
	mountPoint := filepath.Join(mountRoot, "pfs-"+uuid.NewString()[:12])
	if err := os.MkdirAll(mountPoint, 0o700); err != nil {
		return nil, fmt.Errorf("create privacyfs mountpoint: %w", err)
	}

	var st syscall.Stat_t
	if err := syscall.Stat(src, &st); err != nil {
		_ = os.Remove(mountPoint)
		return nil, err
	}

	cfg := &privacyFSCfg{
		sourceDir:    src,
		guard:        opts.Guard,
		userID:       opts.UserID,
		threadID:     opts.ThreadID,
		useRemoteNER: opts.UseRemoteNER,
	}
	lbRoot := &fs.LoopbackRoot{
		Path: src,
		Dev:  uint64(st.Dev),
	}
	rootNode := &privacyNode{
		LoopbackNode: &fs.LoopbackNode{RootData: lbRoot},
		cfg:          cfg,
	}
	lbRoot.RootNode = rootNode

	entryTTL := 250 * time.Millisecond
	zero := time.Duration(0)
	server, err := fs.Mount(mountPoint, rootNode, &fs.Options{
		EntryTimeout:    &entryTTL,
		AttrTimeout:     &zero,
		NegativeTimeout: &entryTTL,
		MountOptions: fuse.MountOptions{
			FsName: "privacyfs",
			Name:   "privacyfs",
			// Avoid stale kernel size caching when masking changes UTF-8 byte length.
			DirectMount: false,
		},
	})
	if err != nil {
		_ = os.Remove(mountPoint)
		return nil, fmt.Errorf("fuse mount: %w", err)
	}
	return &Mount{
		sourceDir:  src,
		mountPoint: mountPoint,
		server:     server,
		cfg:        cfg,
	}, nil
}

type cachedReadEntry struct {
	path     string
	ino      uint64
	origSize int64
	mtim     syscall.Timespec
	vaultVer uint64
	masked   []byte
	elem     *list.Element
}

type inodeKey struct {
	dev uint64
	ino uint64
}

type inodeState struct {
	mu       sync.Mutex
	refs     int
	buf      []byte
	hasBuf   bool
	dirty    bool
	diskSize int64
	diskMtim syscall.Timespec
	vaultVer uint64
}

type privacyFSCfg struct {
	sourceDir    string
	guard        *privacy.Guard
	userID       int64
	threadID     string
	useRemoteNER bool
	syncFile     func(*os.File) error // optional test hook for Fsync durability error injection

	cacheMu    sync.Mutex
	cache      map[string]*cachedReadEntry
	lru        *list.List
	cacheBytes int64

	inodeMu sync.Mutex
	inodes  map[inodeKey]*inodeState
}

func (c *privacyFSCfg) acquireInodeState(key inodeKey) *inodeState {
	c.inodeMu.Lock()
	defer c.inodeMu.Unlock()
	if c.inodes == nil {
		c.inodes = make(map[inodeKey]*inodeState)
	}
	st := c.inodes[key]
	if st == nil {
		st = &inodeState{}
		c.inodes[key] = st
	}
	st.refs++
	return st
}

func (c *privacyFSCfg) releaseInodeState(key inodeKey, st *inodeState) {
	if st == nil {
		return
	}
	c.inodeMu.Lock()
	st.refs--
	if st.refs <= 0 && c.inodes[key] == st {
		delete(c.inodes, key)
	}
	c.inodeMu.Unlock()
}

func (c *privacyFSCfg) activeInodeSize(dev, ino uint64) (uint64, bool) {
	c.inodeMu.Lock()
	st := c.inodes[inodeKey{dev: dev, ino: ino}]
	c.inodeMu.Unlock()
	if st == nil {
		return 0, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.hasBuf {
		return 0, false
	}
	return uint64(len(st.buf)), true
}

func (c *privacyFSCfg) getCachedRead(path string, origSize int64, mtim syscall.Timespec, vaultVer uint64) ([]byte, uint64, bool) {
	return c.getCachedReadIno(path, 0, origSize, mtim, vaultVer)
}

func (c *privacyFSCfg) getCachedReadIno(path string, ino uint64, origSize int64, mtim syscall.Timespec, vaultVer uint64) ([]byte, uint64, bool) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.cache == nil {
		return nil, 0, false
	}
	ent, ok := c.cache[path]
	if !ok || ent.ino != ino || ent.origSize != origSize || ent.mtim != mtim {
		return nil, 0, false
	}
	if c.lru != nil && ent.elem != nil {
		c.lru.MoveToFront(ent.elem)
	}
	out := make([]byte, len(ent.masked))
	copy(out, ent.masked)
	return out, ent.vaultVer, true
}

func (c *privacyFSCfg) putCachedRead(path string, origSize int64, mtim syscall.Timespec, vaultVer uint64, masked []byte) {
	c.putCachedReadIno(path, 0, origSize, mtim, vaultVer, masked)
}

func (c *privacyFSCfg) putCachedReadIno(path string, ino uint64, origSize int64, mtim syscall.Timespec, vaultVer uint64, masked []byte) {
	if len(masked) > maxCacheEntryBytes {
		return
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.cache == nil {
		c.cache = make(map[string]*cachedReadEntry)
		c.lru = list.New()
	}
	if old, ok := c.cache[path]; ok {
		c.cacheBytes -= int64(len(old.masked))
		if old.elem != nil {
			c.lru.Remove(old.elem)
		}
		delete(c.cache, path)
	}
	cp := make([]byte, len(masked))
	copy(cp, masked)
	ent := &cachedReadEntry{
		path:     path,
		ino:      ino,
		origSize: origSize,
		mtim:     mtim,
		vaultVer: vaultVer,
		masked:   cp,
	}
	ent.elem = c.lru.PushFront(ent)
	c.cache[path] = ent
	c.cacheBytes += int64(len(cp))

	for len(c.cache) > maxCacheEntries || c.cacheBytes > maxCacheTotalBytes {
		back := c.lru.Back()
		if back == nil {
			break
		}
		victim := back.Value.(*cachedReadEntry)
		c.lru.Remove(back)
		delete(c.cache, victim.path)
		c.cacheBytes -= int64(len(victim.masked))
	}
}

func (c *privacyFSCfg) invalidateRead(path string) {
	c.cacheMu.Lock()
	if ent, ok := c.cache[path]; ok {
		c.cacheBytes -= int64(len(ent.masked))
		if c.lru != nil && ent.elem != nil {
			c.lru.Remove(ent.elem)
		}
		delete(c.cache, path)
	}
	c.cacheMu.Unlock()
}

type privacyNode struct {
	*fs.LoopbackNode
	cfg *privacyFSCfg

	sizeMu     sync.Mutex
	cachedSize uint64
	cachedMtim syscall.Timespec
	cachedOrig int64
	hasCached  bool
}

var (
	_ fs.NodeWrapChilder = (*privacyNode)(nil)
	_ fs.NodeOpener      = (*privacyNode)(nil)
	_ fs.NodeCreater     = (*privacyNode)(nil)
	_ fs.NodeGetattrer   = (*privacyNode)(nil)
	_ fs.NodeSetattrer   = (*privacyNode)(nil)
	_ fs.NodeRenamer     = (*privacyNode)(nil)
	_ fs.NodeUnlinker    = (*privacyNode)(nil)
)

func (n *privacyNode) WrapChild(_ context.Context, ops fs.InodeEmbedder) fs.InodeEmbedder {
	if lb, ok := ops.(*fs.LoopbackNode); ok {
		return &privacyNode{
			LoopbackNode: lb,
			cfg:          n.cfg,
		}
	}
	return ops
}

func (n *privacyNode) fullPath() string {
	rel := n.Path(n.Root())
	if rel == "" {
		return n.cfg.sourceDir
	}
	return filepath.Join(n.cfg.sourceDir, rel)
}

func (n *privacyNode) relPath() string {
	return n.Path(n.Root())
}

func (n *privacyNode) setCachedMaskedSize(origSize int64, mtim syscall.Timespec, maskedSize uint64) {
	n.sizeMu.Lock()
	n.cachedOrig = origSize
	n.cachedMtim = mtim
	n.cachedSize = maskedSize
	n.hasCached = true
	n.sizeMu.Unlock()
}

func (n *privacyNode) invalidateCachedSize() {
	n.sizeMu.Lock()
	n.hasCached = false
	n.sizeMu.Unlock()
}

func (n *privacyNode) lookupCachedSize(origSize int64, mtim syscall.Timespec) (uint64, bool) {
	n.sizeMu.Lock()
	defer n.sizeMu.Unlock()
	if n.hasCached && n.cachedOrig == origSize && n.cachedMtim == mtim {
		return n.cachedSize, true
	}
	return 0, false
}

func (n *privacyNode) Getattr(ctx context.Context, fh fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if pfh, ok := fh.(*privacyFileHandle); ok {
		return pfh.Getattr(ctx, out)
	}
	errno := n.LoopbackNode.Getattr(ctx, fh, out)
	if errno != 0 {
		return errno
	}
	if out.Mode&syscall.S_IFMT == syscall.S_IFREG {
		var st syscall.Stat_t
		if err := syscall.Lstat(n.fullPath(), &st); err == nil {
			if sz, ok := n.cfg.activeInodeSize(uint64(st.Dev), st.Ino); ok {
				out.Size = sz
			} else if sz, ok := n.lookupCachedSize(st.Size, st.Mtim); ok {
				out.Size = sz
			}
		}
	}
	return 0
}

func (n *privacyNode) Setattr(ctx context.Context, fh fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if pfh, ok := fh.(*privacyFileHandle); ok {
		return pfh.Setattr(ctx, in, out)
	}
	n.cfg.invalidateRead(n.fullPath())
	n.invalidateCachedSize()
	return n.LoopbackNode.Setattr(ctx, fh, in, out)
}

func (n *privacyNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	oldPath := filepath.Join(n.fullPath(), name)
	errno := n.LoopbackNode.Rename(ctx, name, newParent, newName, flags)
	if errno == 0 {
		n.cfg.invalidateRead(oldPath)
		if dstParent, ok := newParent.(*privacyNode); ok {
			n.cfg.invalidateRead(filepath.Join(dstParent.fullPath(), newName))
		}
	}
	return errno
}

func (n *privacyNode) Unlink(ctx context.Context, name string) syscall.Errno {
	target := filepath.Join(n.fullPath(), name)
	errno := n.LoopbackNode.Unlink(ctx, name)
	if errno == 0 {
		n.cfg.invalidateRead(target)
	}
	return errno
}

func openBackingFile(full string, flags uint32) (*os.File, bool, error) {
	accMode := flags & syscall.O_ACCMODE
	writable := accMode == syscall.O_WRONLY || accMode == syscall.O_RDWR
	if writable {
		f, err := os.OpenFile(full, os.O_RDWR|syscall.O_NOFOLLOW, 0)
		if err != nil && errors.Is(err, os.ErrPermission) && accMode == syscall.O_WRONLY && (flags&syscall.O_TRUNC != 0) {
			f, err = os.OpenFile(full, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		}
		return f, true, err
	}
	f, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	return f, false, err
}

func statOSFile(f *os.File) (syscall.Stat_t, error) {
	if f == nil {
		return syscall.Stat_t{}, syscall.EBADF
	}
	fi, err := f.Stat()
	if err != nil {
		return syscall.Stat_t{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return syscall.Stat_t{}, syscall.EIO
	}
	return *st, nil
}

func readAllFromStart(f *os.File, limit int64) ([]byte, error) {
	sr := io.NewSectionReader(f, 0, limit)
	return io.ReadAll(sr)
}

func growBuffer(buf []byte, needed int, maxBytes int) ([]byte, syscall.Errno) {
	if needed < 0 || needed > maxBytes {
		return buf, syscall.EFBIG
	}
	if needed <= len(buf) {
		return buf, 0
	}
	if needed <= cap(buf) {
		clear(buf[len(buf):needed])
		return buf[:needed], 0
	}
	newCap := cap(buf) * 2
	if newCap < 4096 {
		newCap = 4096
	}
	if newCap < needed {
		newCap = needed
	}
	if newCap > maxBytes {
		newCap = maxBytes
	}
	grown := make([]byte, needed, newCap)
	copy(grown, buf)
	return grown, 0
}

func (n *privacyNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	rel := n.relPath()
	full := n.fullPath()
	if isPassthroughPath(rel) {
		return n.LoopbackNode.Open(ctx, flags)
	}
	backing, writable, err := openBackingFile(full, flags)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	st, err := statOSFile(backing)
	if err != nil {
		_ = backing.Close()
		return nil, 0, fs.ToErrno(err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		_ = backing.Close()
		return n.LoopbackNode.Open(ctx, flags)
	}
	return n.openHandle(ctx, full, flags, backing, writable, st)
}

func (n *privacyNode) openHandle(ctx context.Context, full string, flags uint32, backing *os.File, writable bool, st syscall.Stat_t) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&syscall.O_TRUNC != 0 && !writable {
		_ = backing.Close()
		return nil, 0, syscall.EACCES
	}

	inoKey := inodeKey{dev: uint64(st.Dev), ino: st.Ino}
	inoState := n.cfg.acquireInodeState(inoKey)

	abortPassthrough := func() (fs.FileHandle, uint32, syscall.Errno) {
		n.cfg.releaseInodeState(inoKey, inoState)
		return fs.NewLoopbackFileFromOS(backing), 0, 0
	}
	abortErr := func(errno syscall.Errno) (fs.FileHandle, uint32, syscall.Errno) {
		_ = backing.Close()
		n.cfg.releaseInodeState(inoKey, inoState)
		return nil, 0, errno
	}

	inoState.mu.Lock()
	// A flush could have completed while acquiring the inode lock. Never
	// clear a freshly written buffer based on the earlier zero-length stat.
	st, err := statOSFile(backing)
	if err != nil {
		inoState.mu.Unlock()
		return abortErr(fs.ToErrno(err))
	}
	if flags&syscall.O_TRUNC != 0 {
		if err := backing.Truncate(0); err != nil {
			inoState.mu.Unlock()
			return abortErr(fs.ToErrno(err))
		}
		if st2, sErr := statOSFile(backing); sErr == nil {
			st = st2
		}
		inoState.buf = inoState.buf[:0]
		inoState.hasBuf = true
		inoState.dirty = false
		inoState.diskSize = st.Size
		inoState.diskMtim = st.Mtim
		n.cfg.invalidateRead(full)
		n.invalidateCachedSize()
	} else if !inoState.hasBuf || (!inoState.dirty && (inoState.diskSize != st.Size || inoState.diskMtim != st.Mtim)) {
		if st.Size > maxInterceptFileBytes {
			inoState.mu.Unlock()
			return abortPassthrough()
		}
		if st.Size > 0 {
			vaultVer := n.cfg.guard.VaultVersion(n.cfg.userID, n.cfg.threadID)
			if cached, cachedVer, ok := n.cfg.getCachedReadIno(full, st.Ino, st.Size, st.Mtim, vaultVer); ok {
				var buf []byte
				if cachedVer == vaultVer {
					buf = cached
				} else {
					updated, changed := n.cfg.guard.ApplyKnownOnly(n.cfg.userID, n.cfg.threadID, string(cached))
					if changed > 0 {
						buf = []byte(updated)
					} else {
						buf = cached
					}
					n.cfg.putCachedReadIno(full, st.Ino, st.Size, st.Mtim, vaultVer, buf)
				}
				inoState.buf = buf
				inoState.hasBuf = true
				inoState.dirty = false
				inoState.diskSize = st.Size
				inoState.diskMtim = st.Mtim
				inoState.vaultVer = vaultVer
				n.setCachedMaskedSize(st.Size, st.Mtim, uint64(len(buf)))
			} else {
				raw, readErr := readAllFromStart(backing, maxInterceptFileBytes+1)
				if readErr != nil {
					inoState.mu.Unlock()
					return abortErr(fs.ToErrno(readErr))
				}
				if int64(len(raw)) > maxInterceptFileBytes || (len(raw) > 0 && isBinaryBytes(raw)) {
					inoState.mu.Unlock()
					return abortPassthrough()
				}
				var buf []byte
				if len(raw) > 0 {
					var masked string
					var maskErr error
					if n.cfg.useRemoteNER {
						masked, _, maskErr = n.cfg.guard.MaskText(ctx, n.cfg.userID, n.cfg.threadID, string(raw))
					} else {
						masked, _, maskErr = n.cfg.guard.MaskTextFast(ctx, n.cfg.userID, n.cfg.threadID, string(raw))
					}
					if maskErr != nil {
						inoState.mu.Unlock()
						return abortErr(syscall.EIO)
					}
					buf = []byte(masked)
					newVer := n.cfg.guard.VaultVersion(n.cfg.userID, n.cfg.threadID)
					n.cfg.putCachedReadIno(full, st.Ino, st.Size, st.Mtim, newVer, buf)
					n.setCachedMaskedSize(st.Size, st.Mtim, uint64(len(buf)))
					inoState.vaultVer = newVer
				}
				inoState.buf = buf
				inoState.hasBuf = true
				inoState.dirty = false
				inoState.diskSize = st.Size
				inoState.diskMtim = st.Mtim
			}
		} else {
			inoState.buf = inoState.buf[:0]
			inoState.hasBuf = true
			inoState.dirty = false
			inoState.diskSize = 0
			inoState.diskMtim = st.Mtim
		}
	} else if !inoState.dirty {
		vaultVer := n.cfg.guard.VaultVersion(n.cfg.userID, n.cfg.threadID)
		if vaultVer != inoState.vaultVer && len(inoState.buf) > 0 {
			updated, changed := n.cfg.guard.ApplyKnownOnly(n.cfg.userID, n.cfg.threadID, string(inoState.buf))
			if changed > 0 {
				inoState.buf = []byte(updated)
			}
			inoState.vaultVer = vaultVer
		}
	}
	inoState.mu.Unlock()

	fh := &privacyFileHandle{
		node:     n,
		path:     full,
		flags:    flags,
		mode:     os.FileMode(st.Mode & 0o7777),
		writable: writable,
		append:   flags&syscall.O_APPEND != 0,
		backing:  backing,
		inoKey:   inoKey,
		inoState: inoState,
	}
	return fh, fuse.FOPEN_DIRECT_IO, 0
}

func (n *privacyNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	childRel := name
	if parentRel := n.relPath(); parentRel != "" {
		childRel = filepath.Join(parentRel, name)
	}
	if isPassthroughPath(childRel) {
		return n.LoopbackNode.Create(ctx, name, flags, mode, out)
	}

	full := filepath.Join(n.fullPath(), name)
	accMode := flags & syscall.O_ACCMODE
	writable := accMode == syscall.O_WRONLY || accMode == syscall.O_RDWR
	// Defer O_TRUNC until we hold the shared inode lock.
	openFlags := int(flags) &^ (syscall.O_ACCMODE | syscall.O_APPEND | syscall.O_TRUNC)
	openFlags |= syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if writable {
		openFlags |= syscall.O_RDWR | syscall.O_CREAT
	} else {
		openFlags |= syscall.O_RDONLY | syscall.O_CREAT
	}
	fd, err := syscall.Open(full, openFlags, mode)
	if err != nil && writable && errors.Is(err, syscall.EACCES) && accMode == syscall.O_WRONLY && flags&syscall.O_TRUNC != 0 {
		fd, err = syscall.Open(full, (openFlags&^syscall.O_ACCMODE)|syscall.O_WRONLY, mode)
	}
	if err != nil {
		return nil, nil, 0, fs.ToErrno(err)
	}
	backing := os.NewFile(uintptr(fd), full)
	st, err := statOSFile(backing)
	if err != nil {
		_ = backing.Close()
		return nil, nil, 0, fs.ToErrno(err)
	}

	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		_ = backing.Close()
		return nil, nil, 0, syscall.EINVAL
	}
	out.FromStat(&st)
	childLB := &fs.LoopbackNode{RootData: n.RootData}
	childNode := &privacyNode{
		LoopbackNode: childLB,
		cfg:          n.cfg,
	}
	stable := fs.StableAttr{
		Mode: uint32(st.Mode),
		Ino:  st.Ino,
	}
	inode := n.NewInode(ctx, childNode, stable)
	// A concurrent creator may already have populated this inode, including
	// unflushed writes. Use the same masking and serialization as Open.
	fh, opts, errno := childNode.openHandle(ctx, full, flags, backing, writable, st)
	if errno != 0 {
		return nil, nil, 0, errno
	}
	if h, ok := fh.(*privacyFileHandle); ok {
		h.inoState.mu.Lock()
		out.Size = uint64(len(h.inoState.buf))
		h.inoState.mu.Unlock()
	}
	return inode, fh, opts, 0
}

type privacyFileHandle struct {
	node     *privacyNode
	path     string
	flags    uint32
	mode     os.FileMode
	writable bool
	append   bool

	backing     *os.File
	inoKey      inodeKey
	inoState    *inodeState
	releaseOnce sync.Once
}

var (
	_ fs.FileReader    = (*privacyFileHandle)(nil)
	_ fs.FileWriter    = (*privacyFileHandle)(nil)
	_ fs.FileFlusher   = (*privacyFileHandle)(nil)
	_ fs.FileReleaser  = (*privacyFileHandle)(nil)
	_ fs.FileFsyncer   = (*privacyFileHandle)(nil)
	_ fs.FileGetattrer = (*privacyFileHandle)(nil)
	_ fs.FileSetattrer = (*privacyFileHandle)(nil)
)

func (h *privacyFileHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h.inoState.mu.Lock()
	defer h.inoState.mu.Unlock()
	if off < 0 || off >= int64(len(h.inoState.buf)) {
		return fuse.ReadResultData(nil), 0
	}
	end := int(off) + len(dest)
	if end > len(h.inoState.buf) {
		end = len(h.inoState.buf)
	}
	chunk := make([]byte, end-int(off))
	copy(chunk, h.inoState.buf[off:end])
	return fuse.ReadResultData(chunk), 0
}

func (h *privacyFileHandle) Write(_ context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.inoState.mu.Lock()
	defer h.inoState.mu.Unlock()
	if !h.writable {
		return 0, syscall.EBADF
	}
	if h.append {
		off = int64(len(h.inoState.buf))
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	if off > maxInterceptFileBytes || int64(len(data)) > maxInterceptFileBytes-off {
		return 0, syscall.EFBIG
	}
	end := int(off) + len(data)
	grown, errno := growBuffer(h.inoState.buf, end, maxInterceptFileBytes)
	if errno != 0 {
		return 0, errno
	}
	h.inoState.buf = grown
	copy(h.inoState.buf[off:end], data)
	h.inoState.dirty = true
	return uint32(len(data)), 0
}

func (h *privacyFileHandle) Getattr(_ context.Context, out *fuse.AttrOut) syscall.Errno {
	h.inoState.mu.Lock()
	defer h.inoState.mu.Unlock()
	st, err := statOSFile(h.backing)
	if err != nil {
		return fs.ToErrno(err)
	}
	out.FromStat(&st)
	out.Size = uint64(len(h.inoState.buf))
	return 0
}

func (h *privacyFileHandle) Setattr(_ context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	h.inoState.mu.Lock()
	defer h.inoState.mu.Unlock()
	if sz, ok := in.GetSize(); ok {
		if !h.writable {
			return syscall.EBADF
		}
		if sz > maxInterceptFileBytes {
			return syscall.EFBIG
		}
		target := int(sz)
		if target <= len(h.inoState.buf) {
			h.inoState.buf = h.inoState.buf[:target]
		} else {
			grown, errno := growBuffer(h.inoState.buf, target, maxInterceptFileBytes)
			if errno != 0 {
				return errno
			}
			h.inoState.buf = grown
		}
		h.inoState.dirty = true
	}
	if mode, ok := in.GetMode(); ok {
		if h.backing != nil {
			if err := h.backing.Chmod(os.FileMode(mode & 0o7777)); err != nil {
				return fs.ToErrno(err)
			}
		}
		h.mode = os.FileMode(mode & 0o7777)
	}
	st, err := statOSFile(h.backing)
	if err != nil {
		return fs.ToErrno(err)
	}
	out.FromStat(&st)
	out.Size = uint64(len(h.inoState.buf))
	return 0
}

func (h *privacyFileHandle) flushLocked() syscall.Errno {
	if !h.writable || !h.inoState.dirty {
		return 0
	}
	if h.backing == nil {
		return syscall.EBADF
	}
	outBytes := h.inoState.buf
	if len(outBytes) > 0 && !isBinaryBytes(outBytes) {
		unmasked := h.node.cfg.guard.UnmaskText(h.node.cfg.userID, h.node.cfg.threadID, string(outBytes))
		outBytes = []byte(unmasked)
	}
	// Do not empty the inode before attempting the write. A failed write
	// (e.g. ENOSPC) must leave the dirty buffer available for retry.
	if len(outBytes) > 0 {
		if _, err := h.backing.WriteAt(outBytes, 0); err != nil {
			return fs.ToErrno(err)
		}
	}
	if err := h.backing.Truncate(int64(len(outBytes))); err != nil {
		return fs.ToErrno(err)
	}
	h.inoState.dirty = false
	h.node.cfg.invalidateRead(h.path)
	if cur := h.node.fullPath(); cur != h.path {
		h.node.cfg.invalidateRead(cur)
	}
	if st, err := statOSFile(h.backing); err == nil {
		h.inoState.diskSize = st.Size
		h.inoState.diskMtim = st.Mtim
		h.node.setCachedMaskedSize(st.Size, st.Mtim, uint64(len(h.inoState.buf)))
	} else {
		h.node.invalidateCachedSize()
	}
	return 0
}

func (h *privacyFileHandle) Flush(_ context.Context) syscall.Errno {
	h.inoState.mu.Lock()
	defer h.inoState.mu.Unlock()
	return h.flushLocked()
}

func (h *privacyFileHandle) Fsync(_ context.Context, _ uint32) syscall.Errno {
	h.inoState.mu.Lock()
	defer h.inoState.mu.Unlock()
	if errno := h.flushLocked(); errno != 0 {
		return errno
	}
	if h.backing == nil {
		return syscall.EBADF
	}
	var syncErr error
	if h.node != nil && h.node.cfg != nil && h.node.cfg.syncFile != nil {
		syncErr = h.node.cfg.syncFile(h.backing)
	} else {
		syncErr = h.backing.Sync()
	}
	if syncErr != nil {
		return fs.ToErrno(syncErr)
	}
	return 0
}

func (h *privacyFileHandle) Release(_ context.Context) syscall.Errno {
	var errno syscall.Errno
	h.releaseOnce.Do(func() {
		h.inoState.mu.Lock()
		errno = h.flushLocked()
		if h.backing != nil {
			if closeErr := h.backing.Close(); closeErr != nil && errno == 0 {
				errno = fs.ToErrno(closeErr)
			}
			h.backing = nil
		}
		h.inoState.mu.Unlock()
		h.node.cfg.releaseInodeState(h.inoKey, h.inoState)
	})
	return errno
}

func isBinaryBytes(b []byte) bool {
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(b)
}

var passthroughDirNames = map[string]bool{
	".git":         true,
	".im-xiaoming":   true,
	"node_modules": true,
	".venv":        true,
	"venv":         true,
	"vendor":       true,
	"__pycache__":  true,
	".cache":       true,
	".next":        true,
	".gradle":      true,
	".turbo":       true,
	".vite":        true,
	"target":       true,
	"build":        true,
	"coverage":     true,
	"dist":         true,
	"bin":          true,
}

var passthroughExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".bmp": true, ".tiff": true,
	".mp4": true, ".mov": true, ".webm": true, ".mp3": true, ".wav": true, ".ogg": true, ".flac": true,
	".pdf": true, ".zip": true, ".tar": true, ".gz": true, ".bz2": true, ".xz": true, ".7z": true, ".rar": true,
	".docx": true, ".xlsx": true, ".pptx": true, ".doc": true, ".xls": true, ".ppt": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".db": true, ".sqlite": true, ".sqlite3": true, ".db-wal": true, ".db-shm": true,
	".wasm": true, ".so": true, ".dylib": true, ".dll": true, ".exe": true, ".o": true, ".a": true, ".pyc": true,
}

func isPassthroughPath(rel string) bool {
	clean := filepath.ToSlash(strings.Trim(rel, "/"))
	if clean == "" {
		return false
	}
	for _, seg := range strings.Split(clean, "/") {
		if passthroughDirNames[seg] {
			return true
		}
	}
	ext := strings.ToLower(filepath.Ext(clean))
	return passthroughExts[ext]
}
