package watch

import (
	"os"
	"path/filepath"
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
