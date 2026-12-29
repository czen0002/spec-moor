//go:build darwin || linux

package inputs

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishCreateOnlyPromotionSource(t *testing.T) {
	for _, kind := range []string{"fixtures", "rules"} {
		for _, variant := range []string{"partial", "identical"} {
			t.Run(kind+"/"+variant, func(t *testing.T) {
				dir, pair := publishPair(t)
				service, err := os.OpenRoot(dir)
				mustPublishSetup(t, err)
				defer service.Close()
				root, err := service.OpenRoot(kind)
				mustPublishSetup(t, err)
				defer root.Close()
				f := stagedFile{NewFile: pair[0], root: root}
				if kind == "rules" {
					f.NewFile = pair[1]
				}
				f.local, err = openStageDirectory(service, []stagedFile{f})
				mustPublishSetup(t, err)
				if f.local != nil {
					defer f.local.Close()
				}
				// Linux normally has no stage name. Give its descriptor a
				// name here to exercise the same substitution on both systems.
				mustPublishSetup(t, f.stageNamed())
				defer f.closePins()
				foreign := []byte("unfinished: [")
				if variant == "identical" {
					foreign = f.Data
				}
				var replacement os.FileInfo
				var path string
				err = f.promoteVia(service, func(parent *os.File, checked *stagedFile) error {
					// The last source check has succeeded. Replace only its directory
					// entry, then perform the actual system call before inspecting it.
					path = filepath.Join(checked.stageRoot().Name(), checked.temp)
					movePinnedFile(t, path)
					mustPublishSetup(t, os.WriteFile(path, foreign, 0o600))
					replacement, err = os.Lstat(path)
					mustPublishSetup(t, err)
					return publishExclusive(parent, checked)
				})
				if replacement == nil {
					t.Fatalf("did not reach promotion: %v", err)
				}
				got, statErr := os.Lstat(path)
				if statErr != nil || !os.SameFile(got, replacement) {
					t.Errorf("moved the replacement: %v", statErr)
				}
				if data, readErr := os.ReadFile(path); readErr != nil || !bytes.Equal(data, foreign) {
					t.Errorf("lost replacement bytes: %v", readErr)
				}
				final, statErr := root.Lstat(f.Name)
				if errors.Is(statErr, os.ErrNotExist) && err != nil {
					return
				}
				mustPublishSetup(t, statErr)
				if os.SameFile(final, replacement) {
					t.Error("published another writer's inode")
				}
				if data, readErr := root.ReadFile(f.Name); readErr != nil || !bytes.Equal(data, f.Data) {
					t.Errorf("published incomplete bytes: %v", readErr)
				}
			})
		}
	}
}
