package inputs

import (
	"crypto/sha256"
	"errors"
	"os"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"
)

// O_TMPFILE leaves no entry that a concurrent writer could edit or replace.
// Closing the pin drops an unpublished stage without any pathname removal.
func (f *stagedFile) stage() error {
	dir, err := f.root.Open(".")
	if err != nil {
		return f.stageError(err)
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return f.stageError(err)
	}
	f.pin = os.NewFile(uintptr(fd), "anonymous stage")
	f.identity, err = f.pin.Stat()
	if err != nil {
		return f.stageError(err)
	}
	f.digest = sha256.Sum256(f.Data)
	_, err = f.pin.Write(f.Data)
	return f.stageError(err)
}

func publishExclusive(dir *os.File, f *stagedFile) error {
	// Unprivileged processes on older kernels may need procfs instead
	// of AT_EMPTY_PATH. Both forms link the pinned inode exclusively.
	source, target := int(f.pin.Fd()), int(dir.Fd())
	err := unix.Linkat(source, "", target, f.Name, unix.AT_EMPTY_PATH)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EINVAL) {
		err = unix.Linkat(unix.AT_FDCWD, "/proc/self/fd/"+strconv.Itoa(source), target, f.Name, unix.AT_SYMLINK_FOLLOW)
	}
	runtime.KeepAlive(f.pin)
	return err
}
