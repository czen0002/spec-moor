package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func serviceDirectory(startDir, explicitDir string) (string, error) {
	if filepath.IsAbs(explicitDir) {
		return filepath.Clean(explicitDir), nil
	}
	start, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	if explicitDir != "" {
		return filepath.Join(start, explicitDir), nil
	}
	for current := start; ; current = filepath.Dir(current) {
		dir := filepath.Join(current, ".specmoor")
		_, err := os.Stat(filepath.Join(dir, "service.yaml"))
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
