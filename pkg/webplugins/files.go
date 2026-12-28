package webplugins

import (
	"crypto/rand"
	"io"
	"os"
	"path/filepath"

	"github.com/pkg/errors"
	"golang.org/x/sys/unix"
)

// Pin the directory and open only single, validated filenames relative to it.
// Checking links with Lstat before a path-based open would leave a race.
func openDirectory(path string) (*os.File, error) {
	return os.OpenFile(filepath.Clean(path), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
}

func openAt(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}

// Open each data directory relative to its pinned parent. Never follow a
// preexisting link or entrust state to a shared or foreign-owned directory.
func privateDirectoryAt(parent *os.File, name string) (*os.File, error) {
	if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	dir, err := openAt(parent, name, os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		dir.Close()
		return nil, err
	}
	if int(stat.Uid) != os.Geteuid() || stat.Mode&0o777 != 0o700 {
		dir.Close()
		return nil, errors.New("web plugin data directory must be private (0700) and owned by the daemon user")
	}
	return dir, nil
}

func readFile(dir *os.File, name string, limit int64) ([]byte, error) {
	f, err := openAt(dir, name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.Errorf("file exceeds %d bytes", limit)
	}
	return data, err
}

func replaceFile(dir *os.File, name string, data []byte) error {
	tmp := ".tmp-" + rand.Text()
	f, err := openAt(dir, tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	fd := int(dir.Fd())
	defer unix.Unlinkat(fd, tmp, 0)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return unix.Renameat(fd, tmp, fd, name)
}
