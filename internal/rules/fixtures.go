package rules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// fixtureLoader reads each referenced path once while compiling a Snapshot.
type fixtureLoader struct {
	directory string
	root      *os.Root
	data      map[string][]byte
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
		f.data = make(map[string][]byte)
	}
	if data, ok := f.data[path]; ok {
		return data, nil
	}
	info, err := f.root.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Fixture %q must be a regular file", path)
	}
	contents, err := f.root.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read Fixture %q: %w", path, err)
	}
	f.data[path] = contents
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
