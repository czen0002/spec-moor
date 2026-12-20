// Package watch tracks reload inputs with parent-directory notifications.
package watch

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/czen/specmoor/internal/inputs"
	"github.com/fsnotify/fsnotify"
)

type Watcher struct {
	source  *fsnotify.Watcher
	changed chan struct{}
	done    chan struct{}
	mu      sync.RWMutex
	targets map[string]string
	watched map[string]os.FileInfo
	rescan  atomic.Bool
}

func New() (*Watcher, error) {
	w := &Watcher{changed: make(chan struct{}, 1)}
	err := w.replace(nil)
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
	if _, ok := w.targets[name]; ok {
		return true
	}
	suffix := w.targets[filepath.Dir(name)]
	return suffix != "" && strings.HasSuffix(name, suffix) && !strings.HasPrefix(filepath.Base(name), ".#")
}

// Update installs the new watch set. Only the reload coordinator calls it.
func (w *Watcher) Update(paths []inputs.Path) error {
	directories := make(map[string]os.FileInfo)
	targets := make(map[string]string)
	for _, dependency := range paths {
		addDependency(dependency, directories, targets)
	}

	w.mu.Lock()
	w.targets = targets
	w.mu.Unlock()

	if !w.rescan.Swap(false) && len(directories) == len(w.watched) && len(directories) == len(w.source.WatchList()) {
		same := true
		for dir, info := range directories {
			if previous := w.watched[dir]; previous == nil || !os.SameFile(previous, info) {
				same = false
				break
			}
		}
		if same {
			return nil
		}
	}
	return w.replace(directories)
}

func (w *Watcher) replace(directories map[string]os.FileInfo) error {
	source, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go w.receive(source.Events, source.Errors, done)

	var failures []error
	for dir := range directories {
		if err := source.Add(dir); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				w.signal()
			} else {
				failures = append(failures, err)
			}
			delete(directories, dir)
		}
	}
	if len(failures) != 0 {
		source.Close()
		<-done
		return errors.Join(failures...)
	}
	// A renamed directory can leave child watches attached to the previous inode.
	// Keep the previous watcher alive until its replacement is registered.
	if w.source != nil {
		w.source.Close()
		<-w.done
	}
	w.source, w.done, w.watched = source, done, directories
	return nil
}

func addDependency(dependency inputs.Path, dirs map[string]os.FileInfo, targets map[string]string) {
	name := filepath.Clean(dependency.Name)
	boundary := dependency.Boundary
	if boundary != "" {
		addParent(boundary, "", dirs, targets)
		if info, err := os.Lstat(boundary); err != nil || !info.IsDir() {
			return
		}
		relative, err := filepath.Rel(boundary, name)
		if err != nil || !filepath.IsLocal(relative) {
			return
		}
		boundary, err = filepath.EvalSymlinks(boundary)
		if err != nil {
			return
		}
		name = filepath.Join(boundary, relative)
	}
	addAliases(name, boundary, dirs, targets, make(map[string]bool))
	if dependency.Suffix != "" {
		if resolved, info := existingDirectory(name, boundary); info != nil {
			dirs[resolved] = info
			targets[resolved] = dependency.Suffix
		}
	}
}

func addAliases(name, boundary string, dirs map[string]os.FileInfo, targets map[string]string, seen map[string]bool) {
	addParent(name, boundary, dirs, targets)
	// Walking the lexical paths also registers the links themselves. Readlink
	// lets us track an allowable target while it is still missing.
	for path := name; path != boundary && path != filepath.Dir(path); path = filepath.Dir(path) {
		target, err := os.Readlink(path)
		if err != nil || seen[path] {
			continue
		}
		seen[path] = true
		addParent(path, boundary, dirs, targets)
		if filepath.IsAbs(target) {
			if boundary != "" {
				continue
			}
		} else {
			target = filepath.Join(filepath.Dir(path), target)
		}
		suffix, err := filepath.Rel(path, name)
		if err != nil {
			continue
		}
		alternate := filepath.Join(target, suffix)
		if boundary != "" {
			relative, err := filepath.Rel(boundary, alternate)
			if err != nil || !filepath.IsLocal(relative) {
				continue
			}
		}
		addAliases(alternate, boundary, dirs, targets, seen)
	}
}

func addParent(name, boundary string, dirs map[string]os.FileInfo, targets map[string]string) {
	for dir := filepath.Dir(name); dir != name; dir = filepath.Dir(name) {
		if resolved, info := existingDirectory(dir, boundary); info != nil {
			dirs[resolved] = info
			eventPath := filepath.Join(resolved, filepath.Base(name))
			if _, found := targets[eventPath]; !found {
				targets[eventPath] = ""
			}
			// Detect removal of the watched directory itself.
			if _, found := targets[resolved]; !found {
				targets[resolved] = ""
			}
			break
		}
		name = dir
	}
}

func existingDirectory(path, boundary string) (string, os.FileInfo) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil
	}
	if boundary != "" {
		relative, err := filepath.Rel(boundary, resolved)
		if err != nil || !filepath.IsLocal(relative) {
			return "", nil
		}
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	return resolved, info
}
