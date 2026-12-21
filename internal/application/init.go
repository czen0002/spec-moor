package application

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
)

// Init loads a read-only Contract and writes starter Service configuration.
func Init(configDir, path string, force bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("a Contract path is required")
	}
	c, err := (libopenapi.Loader{}).Load(path)
	if err != nil {
		return err
	}
	sources := c.Sources()
	if configDir == "" {
		configDir = ".specmoor"
	}
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return err
	}
	for _, filename := range []string{"service.yaml", ".gitignore"} {
		destination := filepath.Join(dir, filename)
		existing, err := os.Stat(destination)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if filename == "service.yaml" && !force {
			return fmt.Errorf("Service configuration %q already exists", destination)
		}
		for _, source := range sources.Paths() {
			info, err := os.Stat(source)
			if err != nil {
				return err
			}
			if os.SameFile(existing, info) {
				return fmt.Errorf("%q is a Contract source", destination)
			}
		}
	}
	relative, err := filepath.Rel(dir, sources.Root())
	if err != nil {
		// Contracts on a different volume require an absolute path.
		relative = sources.Root()
	}
	data, _ := sources.Bytes(sources.Root())
	return config.WriteStarter(dir, filepath.ToSlash(relative), data, force)
}
