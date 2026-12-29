package inputs

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FILE_RENAME_INFORMATION with ReplaceIfExists false. The destination is
// always a single component relative to our open directory.
type renameInformation struct {
	replaceIfExists byte
	root            windows.Handle
	length          uint32
	name            [windows.MAX_PATH]uint16
}

func publishExclusive(dir *os.File, f *stagedFile) error {
	temp, err := windows.NewNTUnicodeString(f.temp)
	if err != nil {
		return err
	}
	root := windows.Handle(dir.Fd())
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: root, ObjectName: temp}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var source windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&source, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &attrs, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(source), f.temp)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(f.identity, info) {
		return errors.New("stage changed before promotion")
	}
	name, err := windows.UTF16FromString(f.Name)
	if err != nil || len(name) > windows.MAX_PATH {
		return errors.New("invalid publication filename")
	}
	rename := renameInformation{root: root, length: uint32((len(name) - 1) * 2)}
	copy(rename.name[:], name)
	return windows.NtSetInformationFile(source, &status, (*byte)(unsafe.Pointer(&rename)), uint32(unsafe.Sizeof(rename)), windows.FileRenameInformation)
}
