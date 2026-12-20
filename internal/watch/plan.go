package watch

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/czen/specmoor/internal/inputs"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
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
	name := p.addAliases(dependency.Name)
	if name != "" && dependency.Suffix != "" {
		if dir, info := existingDirectory(name); info != nil {
			p.addDirectory(dir, inputs.Path{Name: dir}, info)
			p.targets[eventPathKey(dir)] = dependency.Suffix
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

func (p watchPlan) addAliases(path string) string {
	volume := filepath.VolumeName(path)
	dir := volume + string(os.PathSeparator)
	parts := strings.Split(filepath.ToSlash(path[len(volume):]), "/")
	links := 0
	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			dir = filepath.Dir(dir)
			continue
		}
		next := filepath.Join(dir, part)
		info, err := os.Lstat(next)
		if err != nil || !info.IsDir() || len(parts) == 0 {
			p.addParent(next)
		}
		if err != nil {
			return ""
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if !info.IsDir() && len(parts) != 0 {
				return ""
			}
			dir = next
			continue
		}
		// Resolve the link before interpreting any following parent component.
		target, err := os.Readlink(next)
		links++
		if err != nil || target == "" || links > 64 {
			return ""
		}
		if targetVolume := filepath.VolumeName(target); targetVolume != "" {
			volume = targetVolume
			dir = volume + string(os.PathSeparator)
			target = target[len(volume):]
		} else if os.IsPathSeparator(target[0]) {
			dir = volume + string(os.PathSeparator)
		}
		parts = append(strings.Split(filepath.ToSlash(target), "/"), parts...)
	}
	return dir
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
	name = eventPathKey(name)
	if _, found := p.targets[name]; !found {
		p.targets[name] = ""
	}
}

var eventPathFold = cases.Fold()

func eventPathKey(name string) string {
	if runtime.GOOS == "darwin" {
		// Case folding may denormalize a filename.
		name = eventPathFold.String(norm.NFD.String(name))
		return norm.NFD.String(name)
	}
	return strings.ToLower(name)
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
	if err != nil {
		return "", nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	return resolved, info
}
