// Package watch tracks reload inputs with parent-directory notifications.
package watch

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/czen/specmoor/internal/inputs"
	"github.com/fsnotify/fsnotify"
)

type Watcher struct {
	add      func(*fsnotify.Watcher, string) error
	source   *fsnotify.Watcher
	changed  chan struct{}
	done     chan struct{}
	mu       sync.RWMutex
	targets  map[string]string
	observed map[inputs.Path]observation
	watched  map[string]os.FileInfo
	retry    *watchPlan
	rescan   atomic.Bool
}

func New() (*Watcher, error) {
	w := &Watcher{add: (*fsnotify.Watcher).Add, changed: make(chan struct{}, 1)}
	err := w.replace(watchPlan{})
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Watcher) Close() {
	w.source.Close()
	<-w.done
	close(w.changed)
}

func (w *Watcher) Changed() <-chan struct{} { return w.changed }

func (w *Watcher) receive(events <-chan fsnotify.Event, failures <-chan error, done chan<- struct{}) {
	defer close(done)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return
			}
			if w.relevant(event.Name) {
				w.signal()
			}
		case _, ok := <-failures:
			if !ok {
				return
			}
			// Overflow and other watcher errors both require a rescan.
			w.rescan.Store(true)
			w.signal()
		}
	}
}

func (w *Watcher) signal() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (w *Watcher) relevant(name string) bool {
	name = filepath.Clean(name)
	w.mu.RLock()
	defer w.mu.RUnlock()
	if _, ok := w.targets[strings.ToLower(name)]; ok {
		return true
	}
	suffix := w.targets[strings.ToLower(filepath.Dir(name))]
	return suffix != "" && strings.HasSuffix(name, suffix) && !strings.HasPrefix(filepath.Base(name), ".#")
}

// InputsChanged checks for changes directory notifications can miss and retries
// a failed registration on the coordinator's polling interval.
func (w *Watcher) InputsChanged() bool {
	for path, previous := range w.observed {
		if !previous.same(observe(path)) {
			return true
		}
	}
	if w.retry == nil || w.replace(*w.retry) != nil {
		return false
	}
	w.setTargets(w.retry.targets)
	w.retry = nil
	return true
}

// Update installs the new watch set. Only the reload coordinator calls it.
func (w *Watcher) Update(paths []inputs.Path) error {
	plan := watchPlan{make(map[string]watchDirectory), make(map[string]string)}
	observed := make(map[inputs.Path]observation, len(paths))
	for _, dependency := range paths {
		if _, found := observed[dependency]; !found {
			observed[dependency] = observe(dependency)
			plan.addDependency(dependency)
		}
	}
	for _, directory := range plan.directories {
		observed[directory.input] = observation{info: directory.info}
	}
	w.observed = observed

	var err error
	if w.rescan.Swap(false) || w.retry != nil || !w.sameWatches(plan.directories) {
		err = w.replace(plan)
	}
	w.retry = nil
	if err != nil {
		w.retry = &plan
	}
	w.setTargets(plan.targets)
	return err
}

func (w *Watcher) setTargets(targets map[string]string) {
	w.mu.Lock()
	w.targets = maps.Clone(targets)
	w.mu.Unlock()
}

func (w *Watcher) sameWatches(directories map[string]watchDirectory) bool {
	if len(directories) != len(w.watched) || len(directories) != len(w.source.WatchList()) {
		return false
	}
	for dir, directory := range directories {
		if previous := w.watched[dir]; previous == nil || !os.SameFile(previous, directory.info) {
			return false
		}
	}
	return true
}

func (w *Watcher) replace(plan watchPlan) error {
	source, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go w.receive(source.Events, source.Errors, done)

	watched := make(map[string]os.FileInfo)
	var failures []error
	for dir, directory := range plan.directories {
		for info := directory.info; info != nil && watched[dir] == nil; {
			err := w.add(source, dir)
			if err == nil {
				watched[dir] = info
				break
			}
			if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) {
				failures = append(failures, err)
				break
			}
			if directory.input.Boundary != "" {
				// Fixture ancestors are already in the plan.
				break
			}
			var child string
			dir, child, info = nearestParent(dir)
			if info != nil {
				plan.addTarget(dir)
				plan.addTarget(child)
			}
		}
	}
	if err := errors.Join(failures...); err != nil {
		source.Close()
		<-done
		return err
	}
	// Keep the previous watcher alive until its replacement is registered.
	if w.source != nil {
		w.source.Close()
		<-w.done
	}
	w.source, w.done, w.watched = source, done, watched
	return nil
}
