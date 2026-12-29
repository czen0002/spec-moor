package inputs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func publishPair(t *testing.T) (string, []NewFile) {
	t.Helper()
	dir := t.TempDir()
	for _, folder := range []string{"fixtures", "rules"} {
		mustPublishSetup(t, os.Mkdir(filepath.Join(dir, folder), 0o700))
	}
	return dir, []NewFile{
		{Directory: "fixtures", Name: "f.txt", Data: []byte("private")},
		{Directory: "rules", Name: "r.yaml", Data: []byte("fixture: f.txt\n")},
	}
}

func mustPublishSetup(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Move open files aside so their names can be reused immediately even on
// Windows, where deletion may be pending until the last handle is closed.
func movePinnedFile(t *testing.T, path string) {
	t.Helper()
	mustPublishSetup(t, os.Rename(path, filepath.Join(t.TempDir(), "original")))
}

func requireEntries(t *testing.T, path string, count int) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != count {
		t.Fatalf("want %d entries at %s, got %v (%v)", count, path, entries, err)
	}
	return entries
}

func localStage(t *testing.T, dir, folder string) string {
	t.Helper()
	entries := requireEntries(t, filepath.Join(dir, ".local"), 2)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".#specmoor-"+folder+"-") && strings.HasSuffix(entry.Name(), ".tmp") {
			return filepath.Join(dir, ".local", entry.Name())
		}
	}
	t.Fatalf("no retained %s stage in %v", folder, entries)
	return ""
}

// A failed promotion leaves its closed stage for inspection. Check the
// specific residue, including its complete bytes and relative diagnostic.
func requireStage(t *testing.T, service, root, folder string, count int, data []byte, err error) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		requireEntries(t, root, count-1)
		stage := localStage(t, service, folder)
		got, readErr := os.ReadFile(stage)
		if readErr != nil || string(got) != string(data) || !strings.Contains(err.Error(), ".local/"+filepath.Base(stage)) {
			t.Fatalf("missing or incorrect private stage report for %s: %v", folder, err)
		}
		return
	}
	if runtime.GOOS == "linux" {
		requireEntries(t, root, count-1)
		if strings.Contains(err.Error(), ".#specmoor-") {
			t.Fatalf("reported a nonexistent stage: %v", err)
		}
		return
	}
	for _, entry := range requireEntries(t, root, count) {
		if !strings.HasPrefix(entry.Name(), ".#specmoor-") || !strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		got, readErr := os.ReadFile(filepath.Join(root, entry.Name()))
		if readErr != nil || string(got) != string(data) || !strings.Contains(err.Error(), folder+"/"+entry.Name()) {
			t.Fatalf("missing or incorrect stage report for %s: %v", folder, err)
		}
		return
	}
	t.Fatalf("missing stage in %s", folder)
}

func TestPublishCreateOnlyRollback(t *testing.T) {
	for _, change := range []string{"unchanged", "edited", "replaced", "identical replacement", "symlink", "FIFO", "competing Rule"} {
		t.Run(change, func(t *testing.T) {
			if change == "FIFO" && runtime.GOOS == "windows" {
				t.Skip("requires a POSIX FIFO")
			}
			dir, pair := publishPair(t)
			fixtures, rules := filepath.Join(dir, "fixtures"), filepath.Join(dir, "rules")
			fixture, rule := filepath.Join(fixtures, "f.txt"), filepath.Join(rules, "r.yaml")
			injected := errors.New("second publication failed")
			var called bool
			err := publish(dir, pair, func(index int) error {
				if index == 0 {
					for _, folder := range []string{rules, fixtures} {
						if runtime.GOOS == "darwin" {
							localStage(t, dir, filepath.Base(folder))
						}
						if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
							requireEntries(t, folder, 0)
							continue
						}
						stage := requireEntries(t, folder, 1)[0]
						if strings.HasSuffix(stage.Name(), ".yaml") {
							t.Fatal("staging visible to Rule discovery")
						}
					}
					return nil
				}
				called = true
				if got, err := os.ReadFile(fixture); err != nil || string(got) != "private" {
					t.Fatal("Fixture missing or incomplete before Rule publication")
				}
				if _, err := os.Lstat(rule); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("Rule visible too early")
				}
				switch change {
				case "competing Rule":
					mustPublishSetup(t, os.WriteFile(rule, []byte("winner"), 0o600))
					return nil
				case "edited":
					mustPublishSetup(t, os.WriteFile(fixture, []byte("changed"), 0o600))
				case "replaced", "identical replacement":
					movePinnedFile(t, fixture)
					data := "foreign"
					if change == "identical replacement" {
						data = "private"
					}
					mustPublishSetup(t, os.WriteFile(fixture, []byte(data), 0o600))
				case "symlink":
					movePinnedFile(t, fixture)
					mustPublishSetup(t, os.Symlink(filepath.Join(t.TempDir(), "missing"), fixture))
				case "FIFO":
					movePinnedFile(t, fixture)
					mustPublishSetup(t, exec.Command("mkfifo", fixture).Run())
				}
				return injected
			})
			if !called || err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "changed") || strings.Contains(err.Error(), "foreign") {
				t.Fatalf("expected safe second publication failure, got %v", err)
			}
			if change == "competing Rule" {
				if got, err := os.ReadFile(rule); err != nil || string(got) != "winner" {
					t.Fatal("lost competing Rule")
				}
				requireStage(t, dir, rules, "rules", 2, pair[1].Data, err)
			} else {
				if !errors.Is(err, injected) {
					t.Fatalf("lost error: %v", err)
				}
				requireStage(t, dir, rules, "rules", 1, pair[1].Data, err)
			}
			if !strings.Contains(filepath.ToSlash(err.Error()), "fixtures/f.txt") {
				t.Fatalf("missing residual path: %v", err)
			}
			requireEntries(t, fixtures, 1)
			info, statErr := os.Lstat(fixture)
			mustPublishSetup(t, statErr)
			switch change {
			case "symlink":
				if info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("lost replacement symlink")
				}
			case "FIFO":
				if info.Mode()&os.ModeNamedPipe == 0 {
					t.Fatal("lost replacement FIFO")
				}
			default:
				want := map[string]string{"unchanged": "private", "competing Rule": "private", "edited": "changed", "replaced": "foreign", "identical replacement": "private"}[change]
				if got, err := os.ReadFile(fixture); err != nil || string(got) != want {
					t.Fatal("lost unrelated data")
				}
			}
		})
	}
}

func TestPublishCreateOnlyStageSubstitution(t *testing.T) {
	for _, change := range []string{"edit", "replace", "link"} {
		t.Run(change, func(t *testing.T) {
			dir, pair := publishPair(t)
			rules := filepath.Join(dir, "rules")
			var stage string
			err := publish(dir, pair, func(index int) error {
				if index == 1 {
					if runtime.GOOS == "linux" {
						requireEntries(t, rules, 0)
						stage = filepath.Join(rules, ".#specmoor-decoy.tmp")
					} else if runtime.GOOS == "darwin" {
						stage = localStage(t, dir, "rules")
					} else {
						stage = filepath.Join(rules, requireEntries(t, rules, 1)[0].Name())
					}
					if change != "edit" && runtime.GOOS != "linux" {
						movePinnedFile(t, stage)
					}
					if change == "link" {
						return os.Symlink(filepath.Join(t.TempDir(), "absent"), stage)
					}
					return os.WriteFile(stage, []byte("foreign"), 0o600)
				}
				return nil
			})
			if runtime.GOOS == "linux" {
				mustPublishSetup(t, err)
				requireEntries(t, rules, 2)
				if got, readErr := os.ReadFile(filepath.Join(rules, "r.yaml")); readErr != nil || string(got) != string(pair[1].Data) {
					t.Fatal("decoy became a Rule")
				}
			} else {
				prefix, count := "rules/", 1
				if runtime.GOOS == "darwin" {
					prefix, count = ".local/", 0
				}
				if err == nil || stage == "" || !strings.Contains(err.Error(), "fixtures/f.txt") || !strings.Contains(err.Error(), prefix+filepath.Base(stage)) {
					t.Fatalf("missing stage substitution diagnostic: %v", err)
				}
				requireEntries(t, rules, count)
			}
			requireEntries(t, filepath.Join(dir, "fixtures"), 1)
			if got, readErr := os.ReadFile(filepath.Join(dir, "fixtures/f.txt")); readErr != nil || string(got) != "private" {
				t.Fatalf("missing retained Fixture: %v", err)
			}
			info, statErr := os.Lstat(stage)
			mustPublishSetup(t, statErr)
			if change == "link" {
				if info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("lost replacement link")
				}
			} else if got, readErr := os.ReadFile(stage); readErr != nil || string(got) != "foreign" {
				t.Fatal("lost foreign data")
			}
		})
	}
}

func moveOpenDirectory(t *testing.T, from, to string) {
	t.Helper()
	err := os.Rename(from, to)
	const sharingViolation = syscall.Errno(32) // Windows ERROR_SHARING_VIOLATION
	if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, sharingViolation)) {
		t.Skipf("Windows disallowed moving the open directory: %v", err)
	}
	mustPublishSetup(t, err)
}

func TestPublishCreateOnlyParentSwap(t *testing.T) {
	for _, folder := range []string{"rules", "fixtures", "."} {
		t.Run(folder, func(t *testing.T) {
			dir, pair := publishPair(t)
			parent, outside := filepath.Join(dir, folder), t.TempDir()
			moved := filepath.Join(t.TempDir(), "original")
			var called bool
			err := publish(dir, pair, func(index int) error {
				if index == 0 {
					called = true
					moveOpenDirectory(t, parent, moved)
					mustPublishSetup(t, os.Symlink(outside, parent))
				}
				return nil
			})
			if !called || err == nil {
				t.Fatalf("expected rejection of parent swap, got %v", err)
			}
			requireEntries(t, outside, 0)
			for i, name := range []string{"fixtures", "rules"} {
				path := filepath.Join(dir, name)
				if folder == "." {
					path = filepath.Join(moved, name)
				} else if folder == name {
					path = moved
				}
				service := dir
				if folder == "." {
					service = moved
				}
				requireStage(t, service, path, name, 1, pair[i].Data, err)
			}
		})
	}
}

func TestPublishCreateOnlyMovedFixtureParent(t *testing.T) {
	dir, pair := publishPair(t)
	fixtures := filepath.Join(dir, "fixtures")
	moved := filepath.Join(dir, "moved")
	err := publish(dir, pair, func(index int) error {
		if index == 1 {
			moveOpenDirectory(t, fixtures, moved)
			mustPublishSetup(t, os.Mkdir(fixtures, 0o700))
			mustPublishSetup(t, os.WriteFile(filepath.Join(fixtures, "f.txt"), []byte("private"), 0o600))
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "fixtures/f.txt") {
		t.Fatalf("missing residual path: %v", err)
	}
	requireStage(t, dir, filepath.Join(dir, "rules"), "rules", 1, pair[1].Data, err)
	for _, path := range []string{fixtures, moved} {
		requireEntries(t, path, 1)
		if got, err := os.ReadFile(filepath.Join(path, "f.txt")); err != nil || string(got) != "private" {
			t.Fatalf("lost unverified Fixture in %s", path)
		}
	}
}

func TestPublishCreateOnlyFIFOAtPin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX FIFO")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	mustPublishSetup(t, err)
	defer root.Close()
	f := stagedFile{root: root, temp: ".#stage"}
	writer, err := root.OpenFile(f.temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	mustPublishSetup(t, err)
	defer writer.Close()
	f.identity, err = writer.Stat()
	mustPublishSetup(t, err)
	if !f.owns(f.temp) {
		t.Fatal("missing initial stage")
	}
	// Replace the checked name immediately before acquiring its read handle.
	mustPublishSetup(t, root.Remove(f.temp))
	mustPublishSetup(t, exec.Command("mkfifo", filepath.Join(dir, f.temp)).Run())
	done := make(chan error, 1)
	go func() { done <- f.pinIdentity() }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("accepted FIFO as the staged file")
		}
	case <-time.After(2 * time.Second):
		// Release a blocking read so a regression cannot hang the test suite.
		wake, err := root.OpenFile(f.temp, os.O_RDWR, 0)
		mustPublishSetup(t, err)
		defer wake.Close()
		select {
		case <-done:
			t.Error("opening the stage waited for a FIFO writer")
		case <-time.After(2 * time.Second):
			t.Fatal("opening the stage did not return")
		}
	}
	if f.pin != nil {
		f.pin.Close()
	}
}

func TestPublishCreateOnlyCleanupFailure(t *testing.T) {
	dir, pair := publishPair(t)
	fixtures := filepath.Join(dir, "fixtures")
	var replacement string
	err := publish(dir, pair, func(index int) error {
		if index == 0 {
			if runtime.GOOS == "linux" {
				requireEntries(t, fixtures, 0)
				replacement = filepath.Join(fixtures, ".#specmoor-decoy.tmp")
			} else if runtime.GOOS == "darwin" {
				replacement = localStage(t, dir, "fixtures")
			} else {
				replacement = filepath.Join(fixtures, requireEntries(t, fixtures, 1)[0].Name())
			}
		} else {
			// Only Windows consumes the stage. Reuse the original name.
			if runtime.GOOS == "darwin" {
				movePinnedFile(t, replacement)
			}
			requireEntries(t, fixtures, 1)
			file, err := os.OpenFile(replacement, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			mustPublishSetup(t, err)
			_, err = file.WriteString("foreign")
			mustPublishSetup(t, err)
			mustPublishSetup(t, file.Close())
		}
		return nil
	})
	if runtime.GOOS == "linux" {
		mustPublishSetup(t, err)
	} else if err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "foreign") {
		t.Fatalf("expected safe cleanup error, got %v", err)
	}
	prefix := "fixtures/"
	if runtime.GOOS == "darwin" {
		prefix = ".local/"
	}
	if err != nil && !strings.Contains(err.Error(), prefix+filepath.Base(replacement)) {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(replacement); readErr != nil || string(got) != "foreign" {
		t.Fatal("lost replacement during cleanup")
	}
	for _, f := range pair {
		name := f.Directory + "/" + f.Name
		if got, readErr := os.ReadFile(filepath.Join(dir, name)); readErr != nil || string(got) != string(f.Data) {
			t.Fatalf("lost published %s", name)
		}
		if err != nil && !strings.Contains(err.Error(), name) {
			t.Errorf("missing published path %q in %v", name, err)
		}
	}
}

func TestPublishCreateOnlyDirectorySubstitution(t *testing.T) {
	for _, scope := range []string{"Service", "child"} {
		for _, kind := range []string{"FIFO", "symlink to checked directory"} {
			t.Run(scope+"/"+kind, func(t *testing.T) {
				if kind == "FIFO" && runtime.GOOS == "windows" {
					t.Skip("requires a POSIX FIFO")
				}
				dir := t.TempDir()
				target := filepath.Join(dir, "rules")
				mustPublishSetup(t, os.Mkdir(target, 0o700))
				name, lstat, open := target, os.Lstat, os.OpenRoot
				if scope == "child" {
					parent, err := os.OpenRoot(dir)
					mustPublishSetup(t, err)
					defer parent.Close()
					name, lstat, open = "rules", parent.Lstat, parent.OpenRoot
				}
				called := false
				got, err := openDirectory(name, lstat, func(path string) (*os.Root, error) {
					called = true
					mustPublishSetup(t, os.Rename(target, filepath.Join(dir, "original")))
					if kind != "FIFO" {
						mustPublishSetup(t, os.Symlink("original", target))
						return open(path)
					}
					mustPublishSetup(t, exec.Command("mkfifo", target).Run())
					done := make(chan struct{})
					var result *os.Root
					var openErr error
					go func() {
						result, openErr = open(path)
						close(done)
					}()
					select {
					case <-done:
					case <-time.After(2 * time.Second):
						wake, err := os.OpenFile(target, os.O_RDWR, 0)
						mustPublishSetup(t, err)
						defer wake.Close()
						select {
						case <-done:
							t.Error("directory open waited for a FIFO writer")
						case <-time.After(2 * time.Second):
							t.Fatal("directory open did not return")
						}
					}
					return result, openErr
				})
				if got != nil {
					got.Close()
				}
				if !called || err == nil {
					t.Fatalf("expected rejection of substituted directory, got %v", err)
				}
			})
		}
	}
}

func TestPublishCreateOnlyWriterError(t *testing.T) {
	dir := t.TempDir()
	writer, err := os.Create(filepath.Join(dir, ".#stage"))
	mustPublishSetup(t, err)
	mustPublishSetup(t, writer.Close())
	_, err = writer.Write([]byte("private"))
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("expected closed writer failure, got %v", err)
	}
	f := stagedFile{NewFile: NewFile{Directory: "fixtures", Name: "f.txt"}}
	got := f.stageError(err)
	if !errors.Is(got, os.ErrClosed) || !strings.Contains(got.Error(), "write") || !strings.Contains(got.Error(), "\"fixtures/f.txt\"") ||
		strings.Contains(got.Error(), dir) || strings.Contains(got.Error(), ".#stage") || strings.Contains(got.Error(), "private") {
		t.Fatalf("expected relative destination, operation and cause, got %v", got)
	}
}

func TestPublishCreateOnlyAfterVerification(t *testing.T) {
	for _, kind := range []string{"Fixture", "stage"} {
		for _, data := range []string{"foreign", "private"} {
			t.Run(kind+"/"+data, func(t *testing.T) {
				dir, pair := publishPair(t)
				service, err := os.OpenRoot(dir)
				mustPublishSetup(t, err)
				defer service.Close()
				root, err := service.OpenRoot("fixtures")
				mustPublishSetup(t, err)
				defer root.Close()
				f := stagedFile{NewFile: pair[0], root: root}
				mustPublishSetup(t, f.stageNamed())
				defer f.closePins()
				name := f.temp
				if kind == "Fixture" {
					name = f.Name
					mustPublishSetup(t, f.promote(service))
				}
				path := filepath.Join(dir, "fixtures", name)
				var replacement os.FileInfo
				err = f.residual(name, func(checked string) bool {
					if !f.unchanged(service, checked) {
						t.Fatal("expected verification to succeed")
					}
					// Swap the verified entry before cleanup can act on that result.
					movePinnedFile(t, path)
					mustPublishSetup(t, os.WriteFile(path, []byte(data), 0o600))
					replacement, err = os.Lstat(path)
					mustPublishSetup(t, err)
					return true
				})
				got, statErr := os.Lstat(path)
				if statErr != nil || replacement == nil || !os.SameFile(replacement, got) {
					t.Fatalf("lost replacement: %v", statErr)
				}
				if b, readErr := os.ReadFile(path); readErr != nil || string(b) != data {
					t.Fatal("replacement contents changed")
				}
				if err == nil || !strings.Contains(err.Error(), "fixtures/"+name) || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), data) {
					t.Fatalf("unsafe or missing residual: %v", err)
				}
			})
		}
	}
}
