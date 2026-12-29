package inputs

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameExclusive(dir *os.File, f *stagedFile) error {
	fd := int(dir.Fd())
	return unix.RenameatxNp(fd, f.temp, fd, f.Name, unix.RENAME_EXCL)
}
