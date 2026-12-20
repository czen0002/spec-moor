package inputs

import (
	"errors"
	"os"
)

func OpenFixtureRoot(path string) (*os.Root, error) {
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
