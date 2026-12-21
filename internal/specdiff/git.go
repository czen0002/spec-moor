package specdiff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/czen/specmoor/internal/contract"
)

const FileBaselineHint = "use --base <file-path> to supply a file"

// Baseline holds the captured Contract and identifies its file or pinned commit.
type Baseline struct {
	Contract *contract.Contract
	Identity string
	FromGit  bool
}

// BaselineError identifies the attempted baseline independently of the load error.
type BaselineError struct {
	Context string
	err     error
}

func (e *BaselineError) Error() string { return fmt.Sprintf("%s: %v", e.Context, e.err) }
func (e *BaselineError) Unwrap() error { return e.err }

type baselineLoader interface {
	contract.Loader
	LoadFrom(path string, readFile func(string) ([]byte, error)) (*contract.Contract, error)
}

// LoadBaseline prefers a file in the caller's directory over a Git ref.
func LoadBaseline(candidatePath, base string, loader baselineLoader) (Baseline, error) {
	if base != "" {
		info, err := os.Stat(base)
		switch {
		case err == nil && info.Mode().IsRegular():
			c, err := loader.Load(base)
			if err != nil {
				return Baseline{}, &BaselineError{Context: "read baseline Contract file", err: err}
			}
			return Baseline{Contract: c, Identity: c.Sources().Root()}, nil
		case errors.Is(err, fs.ErrPermission):
			return Baseline{}, &BaselineError{Context: "read baseline Contract file", err: err}
		}
	}

	if base == "" {
		base = "HEAD"
	}
	baseline, err := loadGitBaseline(candidatePath, base, loader)
	if err != nil {
		context := fmt.Sprintf("read Git baseline Contract at %q (%s)", base, FileBaselineHint)
		return Baseline{}, &BaselineError{Context: context, err: err}
	}
	return baseline, nil
}

func loadGitBaseline(candidatePath, ref string, loader baselineLoader) (Baseline, error) {
	if strings.HasPrefix(ref, "-") {
		return Baseline{}, fmt.Errorf("invalid Git ref %q: refs cannot start with '-'", ref)
	}
	candidate, err := filepath.Abs(candidatePath)
	if err != nil {
		return Baseline{}, err
	}
	dir, candidate, err := gitDiscoveryPath(candidate)
	if err != nil {
		return Baseline{}, err
	}
	root, err := gitCommand(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return Baseline{}, fmt.Errorf("discover Git repository from %q: %w", dir, err)
	}
	repo := strings.TrimSuffix(string(root), "\n")
	output, err := gitCommand(repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return Baseline{}, fmt.Errorf("resolve Git ref %q to a commit: %w", ref, err)
	}
	commit := strings.TrimSpace(string(output))
	c, err := loader.LoadFrom(candidate, func(path string) ([]byte, error) {
		return readGitBaselineFile(repo, commit, path)
	})
	if err != nil {
		return Baseline{}, err
	}
	return Baseline{Contract: c, Identity: commit, FromGit: true}, nil
}

func gitDiscoveryPath(candidate string) (dir, file string, err error) {
	volume := filepath.VolumeName(candidate)
	separator := string(filepath.Separator)
	dir = volume + separator
	pending := strings.TrimPrefix(candidate[len(volume):], separator)
	for {
		name, rest, more := strings.Cut(pending, separator)
		if !more {
			return dir, filepath.Join(dir, name), nil
		}
		next := filepath.Join(dir, name)
		if info, err := os.Lstat(next); err != nil || !info.IsDir() {
			// Below a working tree root, leave unresolved components for the pinned commit.
			for parent := dir; ; parent = filepath.Dir(parent) {
				if _, err := os.Lstat(filepath.Join(parent, ".git")); !errors.Is(err, fs.ErrNotExist) {
					return dir, filepath.Join(dir, pending), nil
				}
				if filepath.Dir(parent) == parent {
					break
				}
			}
			next, err = filepath.EvalSymlinks(next)
			if err != nil {
				return "", "", err
			}
		}
		dir, pending = next, rest
	}
}

func readGitBaselineFile(repo, commit, file string) ([]byte, error) {
	relative, err := filepath.Rel(repo, file)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return nil, fmt.Errorf("Contract source %q is outside the Git repository", file)
	}

	// Resolve each tree component before interpreting a symlink's parent traversal.
	dir, pending := ".", filepath.ToSlash(relative)
	links := 0
	for pending != "" {
		name, rest, more := strings.Cut(pending, "/")
		pending = rest
		switch name {
		case "", ".":
			continue
		case "..":
			if dir == "." {
				return nil, fmt.Errorf("Contract source %q resolves outside the Git repository", relative)
			}
			dir = path.Dir(dir)
			continue
		}
		current := path.Join(dir, name)
		entry, err := gitCommand(repo, "ls-tree", "-z", "--full-tree", commit, "--", current)
		if err != nil {
			return nil, fmt.Errorf("find %q in Git commit %s: %w", current, commit, err)
		}
		if len(entry) == 0 {
			return nil, &fs.PathError{Op: "read Git commit " + commit, Path: file, Err: fs.ErrNotExist}
		}
		header, listed, _ := strings.Cut(string(entry), "\t")
		if listed != current+"\x00" {
			break
		}
		mode, _, _ := strings.Cut(header, " ")
		switch mode {
		case "040000":
			dir = current
		case "100644", "100755", "120000":
			link := mode == "120000"
			if !link && more {
				return nil, fmt.Errorf("Contract source %q in Git commit %s is not a directory", current, commit)
			}
			data, err := gitCommand(repo, "show", commit+":"+current)
			if err != nil {
				return nil, fmt.Errorf("read %q in Git commit %s: %w", current, commit, err)
			}
			if !link {
				return data, nil
			}
			links++
			// shortcut: bound link traversal to Git's 40-link limit, revisit if Contracts need longer chains.
			if links > 40 {
				return nil, fmt.Errorf("Contract source %q in Git commit %s has a symlink loop or exceeds 40 symlinks", relative, commit)
			}
			target := filepath.ToSlash(string(data))
			if strings.HasPrefix(target, "/") || filepath.VolumeName(target) != "" {
				return nil, fmt.Errorf("Contract source %q resolves outside the Git repository", relative)
			}
			if target == "" || strings.ContainsRune(target, '\x00') {
				return nil, fmt.Errorf("Contract source %q in Git commit %s has an invalid symlink target", current, commit)
			}
			pending = target
			if more {
				pending += "/" + rest
			}
		default:
			return nil, fmt.Errorf("Contract source %q in Git commit %s must be a regular file", current, commit)
		}
	}
	return nil, fmt.Errorf("Contract source %q in Git commit %s must be a regular file", relative, commit)
}

func gitCommand(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"--no-pager", "--no-replace-objects", "--literal-pathspecs"}, args...)...)
	cmd.Dir = dir
	for _, entry := range cmd.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS",
			"GIT_DIR", "GIT_GRAFT_FILE", "GIT_IMPLICIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_NAMESPACE", "GIT_OBJECT_DIRECTORY",
			"GIT_PREFIX", "GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE", "GIT_WORK_TREE",
			"GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS", "GIT_LITERAL_PATHSPECS":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
}
