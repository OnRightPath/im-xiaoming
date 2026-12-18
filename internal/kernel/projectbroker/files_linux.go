package projectbroker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"im-xiaoming/internal/pkg/runner"
)

var errUnsafe = errors.New("unsafe project file")

type Identity struct{ Dev, Ino uint64 }

func DirectoryIdentity(dir string) (Identity, error) {
	root, err := openProject(dir)
	if err != nil {
		return Identity{}, err
	}
	defer root.Close()
	return root.identity, nil
}

type project struct {
	*os.File
	identity Identity
}

const directory = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC

func openProject(dir string) (*project, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{Flags: directory, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &project{os.NewFile(uintptr(fd), dir), Identity{uint64(st.Dev), st.Ino}}, nil
}

func openBeneath(fd int, name string, flags uint64) (int, error) {
	child, err := unix.Openat2(fd, name, &unix.OpenHow{Flags: flags | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EXDEV) || errors.Is(err, unix.ENOTDIR) {
		return -1, errUnsafe
	}
	return child, err
}

func (p *project) read(name string) (*runner.File, error) {
	return readAt(int(p.Fd()), name)
}

func readAt(parent int, name string) (*runner.File, error) {
	fd, err := openBeneath(parent, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Mode&07000 != 0 || st.Size > runner.MaxFile {
		return nil, errUnsafe
	}
	b := make([]byte, st.Size+1)
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if int64(n) != st.Size {
		return nil, errUnsafe
	}
	return &runner.File{Text: string(b[:n]), Mode: os.FileMode(st.Mode & 0777)}, nil
}

func equal(a, b *runner.File) bool { return a == b || a != nil && b != nil && *a == *b }

func (p *project) parent(name string, create bool) (int, error) {
	dir := path.Dir(name)
	fd, err := openBeneath(int(p.Fd()), dir, directory)
	if !create || !errors.Is(err, unix.ENOENT) {
		return fd, err
	}
	fd, err = openBeneath(int(p.Fd()), ".", directory)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(dir, "/") {
		if err = unix.Mkdirat(fd, part, 0755); err != nil && !errors.Is(err, unix.EEXIST) {
			unix.Close(fd)
			return -1, err
		}
		next, err := openBeneath(fd, part, directory)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

// Replace an individual directory entry atomically. Check the displaced inode
// too, so a late modification between preflight and rename cannot be discarded.
func (p *project) replace(name string, before, after *runner.File) error {
	fd, err := p.parent(name, before == nil)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	leaf := path.Base(name)
	tmp := ".im-patch-" + uuid.NewString()
	current, err := readAt(fd, leaf)
	if err != nil || !equal(current, before) {
		return fmt.Errorf("%w: %s", ErrConflict, name)
	}
	if after != nil {
		n, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(n), tmp)
		_, err = f.WriteString(after.Text)
		if err == nil {
			err = f.Chmod(after.Mode)
		}
		if err == nil {
			err = f.Sync()
		}
		err = errors.Join(err, f.Close())
		if err != nil {
			unix.Unlinkat(fd, tmp, 0)
			return err
		}
	}
	switch {
	case before == nil:
		err = unix.Renameat2(fd, tmp, fd, leaf, unix.RENAME_NOREPLACE)
	case after == nil:
		err = unix.Renameat2(fd, leaf, fd, tmp, unix.RENAME_NOREPLACE)
	default:
		err = unix.Renameat2(fd, tmp, fd, leaf, unix.RENAME_EXCHANGE)
	}
	if err != nil {
		if after != nil {
			unix.Unlinkat(fd, tmp, 0)
		}
		return err
	}
	if before != nil {
		displaced, readErr := readAt(fd, tmp)
		if readErr != nil || !equal(displaced, before) {
			flag := uint(unix.RENAME_EXCHANGE)
			if after == nil {
				flag = unix.RENAME_NOREPLACE
			}
			if restore := unix.Renameat2(fd, tmp, fd, leaf, flag); restore != nil {
				return fmt.Errorf("recovery required for %q (%s): %w", name, tmp, restore)
			}
			if after != nil {
				unix.Unlinkat(fd, tmp, 0)
			}
			return fmt.Errorf("%w: %s", ErrConflict, name)
		}
		if err = unix.Unlinkat(fd, tmp, 0); err != nil {
			return err
		}
	}
	return unix.Fsync(fd)
}
