package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/czen/specmoor/internal/inputs"
)

func serviceDirectory(startDir, explicitDir string) (string, error) {
	path, err := selectDirectory(startDir, explicitDir, func(dir string) error {
		_, err := os.Stat(filepath.Join(dir, "service.yaml"))
		return err
	})
	if err != nil {
		return "", err
	}
	return filepath.Clean(path), nil
}

// SelectServiceDirectory opens each candidate before looking for service.yaml.
// Publication keeps the chosen handle even while loading a large Contract.
func SelectServiceDirectory(startDir, explicitDir string) (*inputs.ServiceDirectory, error) {
	var selected *inputs.ServiceDirectory
	path, err := selectDirectory(startDir, explicitDir, func(dir string) error {
		candidate, err := inputs.OpenServiceDirectory(dir)
		if err != nil {
			return err
		}
		if err := candidate.HasConfig(); err != nil {
			candidate.Close()
			return err
		}
		selected = candidate
		return nil
	})
	if err != nil {
		return nil, err
	}
	if selected != nil {
		return selected, nil
	}
	return inputs.OpenServiceDirectory(path)
}

func selectDirectory(startDir, explicitDir string, probe func(string) error) (string, error) {
	if filepath.IsAbs(explicitDir) {
		return explicitDir, nil
	}
	start, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	if explicitDir != "" {
		return start + string(filepath.Separator) + explicitDir, nil
	}
	for current := start; ; current = filepath.Dir(current) {
		dir := filepath.Join(current, ".specmoor")
		err := probe(dir)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if filepath.Dir(current) == current {
			return "", fmt.Errorf("no .specmoor/service.yaml found from %q: %w", start, fs.ErrNotExist)
		}
	}
}
