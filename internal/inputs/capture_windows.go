package inputs

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func readCapturedFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return data, err
	}

	// A newly published Rule is visible before the rename handle releases
	// DELETE access. Like the Fixture reader, Root.ReadFile shares delete
	// access on Windows. It can read immediately while that handle is live.
	dir, name := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(name)
}
