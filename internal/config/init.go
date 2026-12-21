package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// WriteStarter writes the configuration scaffold for a loaded Contract.
func WriteStarter(directory, contractPath string, contractBytes []byte, force bool) error {
	var metadata struct {
		Info struct {
			Title string `yaml:"title"`
		} `yaml:"info"`
	}
	if err := yaml.Unmarshal(contractBytes, &metadata); err != nil {
		return errors.New("could not read Contract metadata")
	}
	name := strings.TrimSpace(metadata.Info.Title)
	if name == "" {
		name = filepath.Base(contractPath)
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	data, err := yaml.Marshal(struct {
		Version  int    `yaml:"version"`
		Name     string `yaml:"name"`
		Contract string `yaml:"contract"`
	}{1, name, contractPath})
	if err != nil {
		return err
	}
	for _, name := range []string{"rules", "fixtures"} {
		if err := os.MkdirAll(filepath.Join(directory, name), 0o755); err != nil {
			return err
		}
	}
	if err := ensureHistoryIgnored(filepath.Join(directory, ".gitignore")); err != nil {
		return err
	}
	destination := filepath.Join(directory, "service.yaml")
	if !force {
		return writeNewFile(destination, data)
	}
	return replaceFile(destination, data)
}

func ensureHistoryIgnored(path string) error {
	const pattern = ".local/"
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return writeNewFile(path, []byte(pattern+"\n"))
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q must be a regular file", path)
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	content := string(existing)
	last := strings.TrimRight(content, "\r\n")
	if line := last[strings.LastIndex(last, "\n")+1:]; line == pattern || line == "/"+pattern {
		return nil
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return replaceFile(path, []byte(content+pattern+"\n"))
}

func replaceFile(destination string, data []byte) error {
	staged, err := os.CreateTemp(filepath.Dir(destination), ".specmoor-init-*")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	if _, err := staged.Write(data); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	return os.Rename(staged.Name(), destination)
}

func writeNewFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}
