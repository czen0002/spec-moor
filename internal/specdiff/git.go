package specdiff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/czen/specmoor/internal/contract"
)

// Baseline holds the captured Contract and identifies its file or pinned commit.
type Baseline struct {
	Contract *contract.Contract
	Identity string
}

type baselineLoader interface {
	contract.Loader
	LoadFrom(path string, readFile func(string) ([]byte, error)) (*contract.Contract, error)
}

// LoadBaseline prefers a file in the caller's directory over a Git ref.
func LoadBaseline(candidatePath, base string, loader baselineLoader) (Baseline, error) {
	if base != "" {
		info, err := os.Stat(base)
		switch {
		case err == nil && !info.IsDir():
			c, err := loader.Load(base)
			if err != nil {
				return Baseline{}, fmt.Errorf("read baseline Contract file: %w", err)
			}
			return Baseline{Contract: c, Identity: c.Sources().Root()}, nil
		case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
			return Baseline{}, fmt.Errorf("read baseline Contract file: %w", err)
		}
	}

	baseline, err := loadGitBaseline(candidatePath, base, loader)
	if err != nil {
		return Baseline{}, fmt.Errorf("read Git baseline Contract (use --base <file-path> to supply a file): %w", err)
	}
	return baseline, nil
}

func loadGitBaseline(candidatePath, ref string, loader baselineLoader) (Baseline, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if strings.HasPrefix(ref, "-") {
		return Baseline{}, fmt.Errorf("invalid Git ref %q: refs cannot start with '-'", ref)
	}
	candidate, err := filepath.Abs(candidatePath)
	if err != nil {
		return Baseline{}, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(candidate))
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
	c, err := loader.LoadFrom(filepath.Join(dir, filepath.Base(candidate)), func(path string) ([]byte, error) {
		relative, err := filepath.Rel(repo, path)
		if err != nil || !filepath.IsLocal(relative) || relative == "." {
			return nil, fmt.Errorf("Contract source %q is outside the Git repository", path)
		}
		relative = filepath.ToSlash(relative)
		entry, err := gitCommand(repo, "ls-tree", "-z", "--full-tree", commit, "--", relative)
		if err != nil {
			return nil, fmt.Errorf("find %q in Git commit %s: %w", relative, commit, err)
		}
		if len(entry) == 0 {
			return nil, &fs.PathError{Op: "read Git commit " + commit, Path: path, Err: fs.ErrNotExist}
		}
		header, name, _ := strings.Cut(string(entry), "\t")
		if name != relative+"\x00" || !(strings.HasPrefix(header, "100644 blob ") || strings.HasPrefix(header, "100755 blob ")) {
			return nil, fmt.Errorf("Contract source %q in Git commit %s must be a regular file", relative, commit)
		}
		data, err := gitCommand(repo, "show", commit+":"+relative)
		if err != nil {
			return nil, fmt.Errorf("read %q in Git commit %s: %w", relative, commit, err)
		}
		return data, nil
	})
	if err != nil {
		return Baseline{}, err
	}
	return Baseline{Contract: c, Identity: commit}, nil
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
