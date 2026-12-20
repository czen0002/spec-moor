package watch

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/czen/specmoor/internal/inputs"
)

type watchPlan struct {
	directories map[string]watchDirectory
	targets     map[string]string
}

type watchDirectory struct {
	input inputs.Path
	info  os.FileInfo
}

func (p watchPlan) addDependency(dependency inputs.Path) {
	if dependency.Boundary != "" {
		p.addFixture(dependency)
		return
	}
	name := filepath.Clean(dependency.Name)
	p.addAliases(name, make(map[string]bool))
	if dependency.Suffix != "" {
		if dir, info := existingDirectory(name); info != nil {
			p.addDirectory(dir, inputs.Path{Name: dir}, info)
			p.targets[dir] = dependency.Suffix
		}
	}
}

func (p watchPlan) addFixture(dependency inputs.Path) {
	p.addParent(dependency.Boundary)
	root, err := inputs.OpenFixtureRoot(dependency.Boundary)
	if err != nil {
		return
	}
	defer root.Close()
	parent, err := filepath.EvalSymlinks(filepath.Dir(dependency.Boundary))
	if err != nil {
		return
	}
	base := filepath.Join(parent, filepath.Base(dependency.Boundary))
	name := "."
	parts := strings.Split(filepath.ToSlash(dependency.Name), "/")
	links := 0
	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if name == "." {
				return
			}
			name = filepath.Dir(name)
			continue
		}
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() {
			return
		}
		p.addDirectory(filepath.Join(base, name), inputs.Path{Boundary: dependency.Boundary, Name: name}, info)
		next := filepath.Join(name, part)
		p.addTarget(filepath.Join(base, next))
		info, err = root.Lstat(next)
		if err != nil {
			return
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if !info.IsDir() {
				return
			}
			name = next
			continue
		}
		// Resolve each link before interpreting any following parent component.
		target, err := root.Readlink(next)
		links++
		if err != nil || target == "" || os.IsPathSeparator(target[0]) || filepath.VolumeName(target) != "" || links > 64 {
			return
		}
		parts = append(strings.Split(filepath.ToSlash(target), "/"), parts...)
	}
}

func (p watchPlan) addAliases(name string, seen map[string]bool) {
	p.addParent(name)
	// Track symlinks and their targets, including targets that don't exist yet.
	for path := name; path != filepath.Dir(path); path = filepath.Dir(path) {
		target, err := os.Readlink(path)
		if err != nil || seen[path] {
			continue
		}
		seen[path] = true
		p.addParent(path)
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		suffix, err := filepath.Rel(path, name)
		if err == nil {
			p.addAliases(filepath.Join(target, suffix), seen)
		}
	}
}

func (p watchPlan) addParent(name string) {
	dir, child, info := nearestParent(name)
	if info != nil {
		p.addDirectory(dir, inputs.Path{Name: dir}, info)
		p.addTarget(child)
	}
}

func (p watchPlan) addDirectory(dir string, input inputs.Path, info os.FileInfo) {
	p.directories[dir] = watchDirectory{input, info}
	p.addTarget(dir)
}

func (p watchPlan) addTarget(name string) {
	if _, found := p.targets[name]; !found {
		p.targets[name] = ""
	}
}

func nearestParent(name string) (dir, child string, info os.FileInfo) {
	for parent := filepath.Dir(name); parent != name; parent = filepath.Dir(name) {
		if resolved, existing := existingDirectory(parent); existing != nil {
			return resolved, filepath.Join(resolved, filepath.Base(name)), existing
		}
		name = parent
	}
	return "", "", nil
}

func existingDirectory(path string) (string, os.FileInfo) {
	resolved, err := filepath.EvalSymlinks(path)
	// Watching a volume root can register unrelated files on macOS.
	if err != nil || resolved == filepath.Dir(resolved) {
		return "", nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	return resolved, info
}
