package inputs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublishCreateOnlyAnonymousStage(t *testing.T) {
	dir, pair := publishPair(t)
	service, err := os.OpenRoot(dir)
	mustPublishSetup(t, err)
	defer service.Close()
	for _, file := range pair {
		t.Run(file.Directory, func(t *testing.T) {
			root, err := service.OpenRoot(file.Directory)
			mustPublishSetup(t, err)
			defer root.Close()
			f := stagedFile{NewFile: file, root: root}
			mustPublishSetup(t, f.stage())
			defer f.pin.Close()
			folder := filepath.Join(dir, file.Directory)
			requireEntries(t, folder, 0)
			verified, err := f.pin.Stat()
			mustPublishSetup(t, err)
			mustPublishSetup(t, f.promote(service))
			final, err := root.Lstat(f.Name)
			mustPublishSetup(t, err)
			if !os.SameFile(verified, final) {
				t.Fatal("published a different inode")
			}
			if got, err := root.ReadFile(f.Name); err != nil || string(got) != string(file.Data) {
				t.Fatal("incomplete publication")
			}
			requireEntries(t, folder, 1)
		})
	}
}
