package rules

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/czen/specmoor/internal/inputs"
)

// errFixtureMissing marks absence during confined path lookup, distinct from a read failure.
var errFixtureMissing = errors.New("the Rule Fixture is missing")

func fixtureLookupError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", errFixtureMissing, err)
	}
	return err
}

// fixtureLoader pins each referenced file once while compiling a Snapshot.
type fixtureLoader struct {
	directory string
	capture   *inputs.Capture
	root      *os.Root
	byPath    map[string][]byte
	files     []pinnedFixture
}

type pinnedFixture struct {
	info os.FileInfo
	data []byte
}

func (f *fixtureLoader) pin(path string) (data []byte, err error) {
	if !filepath.IsLocal(path) {
		return nil, fmt.Errorf("Fixture %q must be relative to the Fixture root", path)
	}
	_, name := filepath.Split(path)
	if name == "" || name == "." || name == ".." || strings.IndexByte(path, 0) >= 0 {
		return nil, errors.New("Fixture path must name a regular file")
	}
	if f.capture != nil {
		defer func() {
			root := filepath.Join(f.directory, "fixtures")
			f.capture.Record(inputs.Path{Name: path, Boundary: root}, data, err, func() ([]byte, error) {
				check := fixtureLoader{directory: f.directory}
				defer check.close()
				return check.pin(path)
			})
		}()
	}
	if f.root == nil {
		root, err := inputs.OpenFixtureRoot(filepath.Join(f.directory, "fixtures"))
		if err != nil {
			return nil, fmt.Errorf("open Fixture root: %w", fixtureLookupError(err))
		}
		f.root = root
		f.byPath = make(map[string][]byte)
	}
	if data, ok := f.byPath[path]; ok {
		return data, nil
	}
	// Reject non-regular files before opening them because opening a FIFO
	// can block. Check the opened file as well before reading its contents.
	info, err := f.root.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, fixtureLookupError(err))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Fixture %q must be a regular file", path)
	}
	file, err := f.root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, fixtureLookupError(err))
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Fixture %q must be a regular file", path)
	}
	for _, pinned := range f.files {
		if os.SameFile(pinned.info, info) {
			f.byPath[path] = pinned.data
			return pinned.data, nil
		}
	}
	contents, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, err)
	}
	f.files = append(f.files, pinnedFixture{info: info, data: contents})
	f.byPath[path] = contents
	return contents, nil
}

func (f *fixtureLoader) close() {
	if f.root != nil {
		f.root.Close()
	}
}
