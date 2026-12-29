package inputs

import (
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func openStageDirectory(service *os.Root, files []stagedFile) (*os.Root, error) {
	return prepareLocal(service, files, func(root *os.Root) (unix.Statfs_t, error) {
		var st unix.Statfs_t
		dir, err := root.Open(".")
		if err != nil {
			return st, err
		}
		defer dir.Close()
		err = unix.Fstatfs(int(dir.Fd()), &st)
		return st, err
	})
}

func prepareLocal(service *os.Root, files []stagedFile, volume func(*os.Root) (unix.Statfs_t, error)) (*os.Root, error) {
	requirement := errors.New("Service, .local and destination directories must share one APFS volume")
	base, err := volume(service)
	if err != nil || unix.ByteSliceToString(base.Fstypename[:]) != "apfs" {
		return nil, requirement
	}
	sameVolume := func(root *os.Root) bool {
		info, err := volume(root)
		return err == nil && info.Fsid == base.Fsid && info.Fstypename == base.Fstypename
	}
	for i := range files {
		if !sameVolume(files[i].root) {
			return nil, requirement
		}
	}
	if err := service.Mkdir(".local", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errors.New("cannot create .local staging directory")
	}
	local, err := openDirectory(".local", service.Lstat, service.OpenRoot)
	if err != nil {
		return nil, errors.New("cannot verify .local staging directory")
	}
	if !sameVolume(local) {
		local.Close()
		return nil, requirement
	}
	return local, nil
}

func publishExclusive(dir *os.File, f *stagedFile) error {
	// Clone exclusively from the verified descriptor. A replacement of the
	// stage name cannot alter the source selected by the kernel.
	err := unix.Fclonefileat(int(f.pin.Fd()), int(dir.Fd()), f.Name, 0)
	runtime.KeepAlive(f.pin)
	if err != nil {
		return err
	}
	// The clone has independent identity. Keep it pinned until all pair
	// checks and failure reporting have completed.
	invalid := errors.New("published but could not verify cloned destination")
	info, err := f.root.Lstat(f.Name)
	if err != nil || !info.Mode().IsRegular() || os.SameFile(info, f.identity) {
		return invalid
	}
	f.clone, err = f.root.OpenFile(f.Name, stageReadFlags, 0)
	if err != nil {
		return invalid
	}
	f.cloneIdentity, err = f.clone.Stat()
	if err != nil || !os.SameFile(info, f.cloneIdentity) {
		return invalid
	}
	return nil
}
