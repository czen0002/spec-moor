// Package inputs records the filesystem observations used to build a candidate.
package inputs

import (
	"crypto/sha256"
	"fmt"
	"os"
)

func (c *Capture) ReadFile(path string) ([]byte, error) {
	read := func() ([]byte, error) {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("input %q must be a regular file", path)
		}
		return readCapturedFile(path)
	}
	data, err := read()
	c.Record(Path{Name: path}, data, err, read)
	return data, err
}

type Path struct {
	// Name is absolute unless Boundary is set, when it is the original relative Fixture path.
	Name string
	// Boundary confines file access for Fixtures.
	Boundary string
	// Suffix selects direct child files when Name is a directory listing.
	Suffix string
}

type Capture struct {
	checks map[Path]func() bool
}

// Record retains a dependency even if its original read failed.
func (c *Capture) Record(path Path, data []byte, err error, read func() ([]byte, error)) {
	if c == nil {
		return
	}
	if c.checks == nil {
		c.checks = make(map[Path]func() bool)
	}
	want, wantError := sha256.Sum256(data), errorText(err)
	c.checks[path] = func() bool {
		data, err := read()
		return want == sha256.Sum256(data) && wantError == errorText(err)
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (c *Capture) Paths() []Path {
	paths := make([]Path, 0, len(c.checks))
	for path := range c.checks {
		paths = append(paths, path)
	}
	return paths
}

func (c *Capture) Current() bool {
	for _, check := range c.checks {
		if !check() {
			return false
		}
	}
	return true
}
