package watch

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/inputs"
	"github.com/fsnotify/fsnotify"
)

func TestWatcherRequestsRescanAfterOverflow(t *testing.T) {
	file := filepath.Join(t.TempDir(), "contract.yaml")
	if err := os.WriteFile(file, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	watcher, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)

	dependencies := []inputs.Path{{Name: file}}
	if err := watcher.Update(dependencies); err != nil {
		t.Fatal(err)
	}
	failures := make(chan error)
	done := make(chan struct{})
	go watcher.receive(nil, failures, done)
	t.Cleanup(func() {
		close(failures)
		<-done
	})
	select {
	case failures <- fsnotify.ErrEventOverflow:
	case <-time.After(time.Second):
		t.Fatal("watcher did not receive simulated overflow")
	}
	awaitChange := func() {
		t.Helper()
		select {
		case <-watcher.Changed():
		case <-time.After(time.Second):
			t.Fatal("watcher did not request a rescan")
		}
	}
	awaitChange()
	if err := watcher.Update(dependencies); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitChange()
}

func TestWatcherSignalsWhenMissingSymlinkTargetIsCreated(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	if err := os.MkdirAll(filepath.Join(nested, "branch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/branch", filepath.Join(root, "bridge")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias.yaml")
	if err := os.Symlink("bridge/../status.yaml", alias); err != nil {
		t.Fatal(err)
	}
	watcher, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	if err := watcher.Update([]inputs.Path{{Name: alias}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "status.yaml"), []byte("repaired"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-watcher.Changed():
	case <-time.After(time.Second):
		t.Fatal("watcher did not report creation at the symlink target")
	}
}

func TestWatcherRegistersVolumeRootForTopLevelDependencies(t *testing.T) {
	temp := t.TempDir()
	root := filepath.VolumeName(temp) + string(os.PathSeparator)
	dependency := filepath.Join(root, filepath.Base(filepath.Dir(temp)))
	for _, path := range []string{dependency + ".yaml", filepath.Join(dependency, "contract.yaml")} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			watcher, err := New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(watcher.Close)
			var attempts []string
			watcher.add = func(_ *fsnotify.Watcher, dir string) error {
				attempts = append(attempts, dir)
				if len(attempts) > 1 {
					t.Fatal("watch registration retried past the volume root")
				}
				return os.ErrPermission
			}
			if err := watcher.Update([]inputs.Path{{Name: path}}); err != nil {
				t.Fatal(err)
			}
			if len(attempts) != 1 || attempts[0] != root {
				t.Fatalf("watch registration attempted %v, want [%s]", attempts, root)
			}
		})
	}
}

func TestWatcherKeepsActiveCoverageDuringRegistrationFailure(t *testing.T) {
	active := filepath.Join(t.TempDir(), "active.yaml")
	attempted := filepath.Join(t.TempDir(), "attempted.yaml")
	for _, path := range []string{active, attempted} {
		if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	watcher, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	if err := watcher.Update([]inputs.Path{{Name: active}}); err != nil {
		t.Fatal(err)
	}
	blocked := true
	watcher.add = func(source *fsnotify.Watcher, dir string) error {
		if blocked {
			return syscall.ENOSPC
		}
		return source.Add(dir)
	}
	dependencies := []inputs.Path{{Name: active}, {Name: attempted}}
	if err := watcher.Update(dependencies); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("registration error = %v, want ENOSPC", err)
	}
	if watcher.InputsChanged() {
		t.Fatal("unchanged inputs triggered another evaluation during registration failure")
	}
	if err := os.WriteFile(active, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-watcher.Changed():
	case <-time.After(time.Second):
		t.Fatal("registration failure dropped native coverage for the active file")
	}
	if err := watcher.Update(dependencies); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("registration error = %v, want ENOSPC", err)
	}
	if err := os.WriteFile(attempted, []byte("repair"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !watcher.InputsChanged() {
		t.Fatal("registration failure dropped fallback coverage for the attempted file")
	}
	if err := watcher.Update(dependencies); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("registration error = %v, want ENOSPC", err)
	}
	blocked = false
	if !watcher.InputsChanged() {
		t.Fatal("successful registration did not request another evaluation")
	}
	if watcher.InputsChanged() {
		t.Fatal("successful registration requested more than one evaluation")
	}
	select {
	case <-watcher.Changed():
	default:
	}
	if err := os.WriteFile(attempted, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-watcher.Changed():
	case <-time.After(time.Second):
		t.Fatal("watcher did not report a change to the newly registered input")
	}
}
