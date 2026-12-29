package inputs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPublishCreateOnlyMacOSLocalSwap(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir, pair := publishPair(t)
			local, moved := filepath.Join(dir, ".local"), filepath.Join(dir, "old")
			mustPublishSetup(t, os.Mkdir(local, 0o700))
			outside := t.TempDir()
			err := publish(dir, pair, func(i int) error {
				if i == 0 {
					moveOpenDirectory(t, local, moved)
					if kind == "symlink" {
						return os.Symlink(outside, local)
					}
					return os.Mkdir(local, 0o700)
				}
				return nil
			})
			if err == nil || strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), ".local/") {
				t.Fatalf("expected safe substitution error, got %v", err)
			}
			for _, entry := range requireEntries(t, moved, 2) {
				if !strings.Contains(err.Error(), ".local/"+entry.Name()) {
					t.Error("missing retained path", err)
				}
			}
			for _, path := range []string{local, outside, filepath.Join(dir, "fixtures"), filepath.Join(dir, "rules")} {
				requireEntries(t, path, 0)
			}
		})
	}
}

func TestPublishCreateOnlyMacOSCloneVerification(t *testing.T) {
	for _, kind := range []string{"same size edit", "identical replacement"} {
		t.Run(kind, func(t *testing.T) {
			dir, pair := publishPair(t)
			fixture := filepath.Join(dir, "fixtures/f.txt")
			var after os.FileInfo
			err := publish(dir, pair, func(i int) error {
				if i == 1 {
					data := []byte("altered")
					if kind == "identical replacement" {
						movePinnedFile(t, fixture)
						data = pair[0].Data
					}
					mustPublishSetup(t, os.WriteFile(fixture, data, 0o600))
					var err error
					after, err = os.Lstat(fixture)
					mustPublishSetup(t, err)
				}
				return nil
			})
			if err == nil || after == nil || !strings.Contains(err.Error(), "fixtures/f.txt") || !strings.Contains(err.Error(), ".local/") || strings.Contains(err.Error(), dir) {
				t.Fatalf("expected changed clone and retained stages, got %v", err)
			}
			requireEntries(t, filepath.Join(dir, "rules"), 0)
			got, statErr := os.Lstat(fixture)
			if statErr != nil || !os.SameFile(after, got) {
				t.Fatal("lost changed Fixture")
			}
			b, readErr := os.ReadFile(localStage(t, dir, "fixtures"))
			if readErr != nil || string(b) != string(pair[0].Data) {
				t.Fatal("changed clone affected retained source")
			}
		})
	}
}

func TestPublishCreateOnlyMacOSVolume(t *testing.T) {
	for _, kind := range []string{"non-APFS", "cross-volume target", "cross-volume stage", "inaccessible"} {
		t.Run(kind, func(t *testing.T) {
			dir, pair := publishPair(t)
			service, err := os.OpenRoot(dir)
			mustPublishSetup(t, err)
			defer service.Close()
			files := make([]stagedFile, len(pair))
			for i, f := range pair {
				target, err := service.OpenRoot(f.Directory)
				mustPublishSetup(t, err)
				defer target.Close()
				files[i] = stagedFile{NewFile: f, root: target}
			}
			local, err := prepareLocal(service, files, func(root *os.Root) (unix.Statfs_t, error) {
				var s unix.Statfs_t
				copy(s.Fstypename[:], "apfs")
				switch kind {
				case "non-APFS":
					copy(s.Fstypename[:], "exfat")
				case "cross-volume target":
					if root == files[1].root {
						s.Fsid.Val[0]++
					}
				case "cross-volume stage":
					if filepath.Base(filepath.Clean(root.Name())) == ".local" {
						s.Fsid.Val[0]++
					}
				case "inaccessible":
					return s, &os.PathError{Op: "statfs", Path: dir, Err: os.ErrPermission}
				}
				return s, nil
			})
			if local != nil {
				local.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "APFS") || strings.Contains(err.Error(), dir) {
				t.Fatalf("unsafe volume result %v", err)
			}
			for _, name := range []string{"fixtures", "rules"} {
				requireEntries(t, filepath.Join(dir, name), 0)
			}
		})
	}
}
