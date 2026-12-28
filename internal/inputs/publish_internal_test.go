package inputs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
				requireEntries(t, rules, 1)
			} else {
				if !errors.Is(err, injected) {
					t.Fatalf("lost error: %v", err)
				}
				requireEntries(t, rules, 0)
			}
			if change == "unchanged" || change == "competing Rule" {
				requireEntries(t, fixtures, 0)
				return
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
				want := map[string]string{"edited": "changed", "replaced": "foreign", "identical replacement": "private"}[change]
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
					stage = filepath.Join(rules, requireEntries(t, rules, 1)[0].Name())
					if change != "edit" {
						movePinnedFile(t, stage)
					}
					if change == "link" {
						return os.Symlink(filepath.Join(t.TempDir(), "absent"), stage)
					}
					return os.WriteFile(stage, []byte("foreign"), 0o600)
				}
				return nil
			})
			if err == nil || stage == "" {
				t.Fatalf("expected rejection of stage substitution, got %v", err)
			}
			requireEntries(t, filepath.Join(dir, "fixtures"), 0)
			if change == "edit" {
				requireEntries(t, rules, 0)
			} else {
				requireEntries(t, rules, 1)
				if _, err := os.Lstat(stage); err != nil {
					t.Fatalf("removed foreign entry: %v", err)
				}
			}
		})
	}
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
					mustPublishSetup(t, os.Rename(parent, moved))
					mustPublishSetup(t, os.Symlink(outside, parent))
				}
				return nil
			})
			if !called || err == nil {
				t.Fatalf("expected rejection of parent swap, got %v", err)
			}
			requireEntries(t, outside, 0)
			for _, name := range []string{"fixtures", "rules"} {
				path := filepath.Join(dir, name)
				if folder == "." {
					path = filepath.Join(moved, name)
				} else if folder == name {
					path = moved
				}
				requireEntries(t, path, 0)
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
			mustPublishSetup(t, os.Rename(fixtures, moved))
			mustPublishSetup(t, os.Mkdir(fixtures, 0o700))
			mustPublishSetup(t, os.WriteFile(filepath.Join(fixtures, "f.txt"), []byte("private"), 0o600))
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "fixtures/f.txt") {
		t.Fatalf("missing residual path: %v", err)
	}
	requireEntries(t, filepath.Join(dir, "rules"), 0)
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
		if index == 1 {
			for _, entry := range requireEntries(t, fixtures, 2) {
				if entry.Name() != "f.txt" {
					replacement = filepath.Join(fixtures, entry.Name())
				}
			}
			movePinnedFile(t, replacement)
			mustPublishSetup(t, os.WriteFile(replacement, []byte("foreign"), 0o600))
		}
		return nil
	})
	if err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "foreign") {
		t.Fatalf("expected safe cleanup error, got %v", err)
	}
	if got, readErr := os.ReadFile(replacement); readErr != nil || string(got) != "foreign" {
		t.Fatal("lost replacement during cleanup")
	}
	for _, f := range pair {
		name := f.Directory + "/" + f.Name
		if got, readErr := os.ReadFile(filepath.Join(dir, name)); readErr != nil || string(got) != string(f.Data) {
			t.Fatalf("lost published %s", name)
		}
		if !strings.Contains(err.Error(), name) {
			t.Errorf("missing published path %q in %v", name, err)
		}
	}
}
