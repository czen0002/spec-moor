package rules

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// fixtureLoader pins each referenced file once while compiling a Snapshot.
type fixtureLoader struct {
	directory string
	root      *os.Root
	byPath    map[string][]byte
	files     []pinnedFixture
}

type pinnedFixture struct {
	info os.FileInfo
	data []byte
}

func (f *fixtureLoader) pin(path string) ([]byte, error) {
	if !filepath.IsLocal(path) {
		return nil, fmt.Errorf("Fixture %q must be relative to the Fixture root", path)
	}
	if f.root == nil {
		root, err := openFixtureRoot(f.directory)
		if err != nil {
			return nil, fmt.Errorf("open Fixture root: %w", err)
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
		return nil, fmt.Errorf("read Fixture %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Fixture %q must be a regular file", path)
	}
	file, err := f.root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, err)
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

func openFixtureRoot(directory string) (*os.Root, error) {
	path := filepath.Join(directory, "fixtures")
	expected, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !expected.IsDir() {
		return nil, errors.New("fixtures must be a directory inside the Service configuration directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	// OpenRoot follows the final path component on its own. Check that it
	// opened the same directory that Lstat observed without following links.
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(expected, actual) {
		root.Close()
		return nil, errors.New("the Fixture root changed during loading")
	}
	return root, nil
}

func (f *fixtureLoader) close() {
	if f.root != nil {
		f.root.Close()
	}
}
