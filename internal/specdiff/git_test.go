package specdiff_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
	"github.com/czen/specmoor/internal/testgit"
)

const baselineContract = `openapi: 3.1.0
info: {title: Baseline, version: v1}
paths:
  /baseline:
    get:
      operationId: readBaseline
      responses:
        '204': {description: No content}
`

func TestBaselinePrefersExistingFileWithoutGit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "-baseline.yaml")
	writeBaselineFile(t, file, baselineContract)
	t.Chdir(dir)
	t.Setenv("PATH", dir)

	baseline, err := specdiff.LoadBaseline(filepath.Join(dir, "candidate.yaml"), "-baseline.yaml", libopenapi.Loader{})
	if err != nil {
		t.Fatal(err)
	}
	if operation, found := baseline.Contract.OperationByID("readBaseline"); !found || operation.Path() != "/baseline" {
		t.Fatalf("expected the file baseline Operation, got %v", operation)
	}

	writeBaselineFile(t, file, "invalid Contract")
	_, err = specdiff.LoadBaseline(filepath.Join(dir, "candidate.yaml"), "-baseline.yaml", libopenapi.Loader{})
	if err == nil || !strings.Contains(err.Error(), "read baseline Contract file") {
		t.Fatalf("expected a file baseline diagnostic, got %v", err)
	}
}

func TestBaselineReportsAnInaccessibleFileWithAMatchingGitRef(t *testing.T) {
	repo := initBaselineRepo(t)
	candidate := filepath.Join(repo, "contract.yaml")
	writeBaselineFile(t, candidate, baselineContract)
	testgit.Run(t, repo, "add", ".")
	testgit.Run(t, repo, "commit", "-qm", "baseline")
	const file = "private/baseline.yaml"
	testgit.Run(t, repo, "branch", file)

	dir := t.TempDir()
	writeBaselineFile(t, filepath.Join(dir, file), baselineContract)
	private := filepath.Join(dir, "private")
	if err := os.Chmod(private, 0); err != nil {
		t.Skipf("directory permissions unavailable: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(private, 0o755); err != nil {
			t.Error(err)
		}
	})
	t.Chdir(dir)
	if _, err := os.Stat(file); !errors.Is(err, os.ErrPermission) {
		t.Skipf("directory permissions did not prevent reading file metadata: %v", err)
	}

	_, err := specdiff.LoadBaseline(candidate, file, libopenapi.Loader{})
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "read baseline Contract file") {
		t.Fatalf("expected a file baseline permission diagnostic, got %v", err)
	}
}

func writeBaselineFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGitBaselineUsesCandidateRepositoryAndPinnedReferences(t *testing.T) {
	repo := initBaselineRepo(t)
	candidatePath := filepath.Join(repo, "contracts", "v1", "contract.yaml")
	schemaPath := filepath.Join(repo, "shared", "status.json")
	writeBaselineFile(t, candidatePath, `openapi: 3.1.0
info: {title: Baseline, version: v1}
paths: {}
components:
  schemas:
    Status: {$ref: '../../shared/status.json'}
`)
	writeBaselineFile(t, schemaPath, `{"type":"string","enum":["committed"]}`)
	testgit.Run(t, repo, "add", ".")
	testgit.Run(t, repo, "commit", "-qm", "baseline")
	commit := testgit.Run(t, repo, "rev-parse", "HEAD")
	writeBaselineFile(t, schemaPath, `{"type":"string","enum":["working"]}`)
	if err := os.Remove(candidatePath); err != nil {
		t.Fatal(err)
	}

	otherRepo := initBaselineRepo(t)
	t.Setenv("GIT_DIR", filepath.Join(otherRepo, ".git"))
	t.Setenv("GIT_WORK_TREE", otherRepo)
	t.Chdir(otherRepo)

	baseline, err := specdiff.LoadBaseline(candidatePath, "", libopenapi.Loader{})
	if err != nil {
		t.Fatal(err)
	}
	if baseline.Identity != commit {
		t.Fatalf("baseline identity = %q, want %q", baseline.Identity, commit)
	}
	sources := baseline.Contract.Sources()
	got, ok := sources.Bytes(schemaPath)
	if !ok || string(got) != `{"type":"string","enum":["committed"]}` {
		t.Fatalf("expected the committed reference, got %q from %v", got, sources.Paths())
	}
}

func TestGitBaselineResolvesRefThroughAnUnrelatedWorkingDirectoryEntry(t *testing.T) {
	repo := initBaselineRepo(t)
	candidate := filepath.Join(repo, "contract.yaml")
	writeBaselineFile(t, candidate, baselineContract)
	testgit.Run(t, repo, "add", ".")
	testgit.Run(t, repo, "commit", "-qm", "baseline")
	testgit.Run(t, repo, "branch", "release/v1")
	commit := testgit.Run(t, repo, "rev-parse", "HEAD")

	for _, entry := range []string{"file", "symlink loop"} {
		t.Run(entry, func(t *testing.T) {
			dir := t.TempDir()
			name := filepath.Join(dir, "release")
			if entry == "file" {
				writeBaselineFile(t, name, "unrelated")
			} else if err := os.Symlink("release", name); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}
			t.Chdir(dir)

			baseline, err := specdiff.LoadBaseline(candidate, "release/v1", libopenapi.Loader{})
			if err != nil {
				t.Fatal(err)
			}
			if baseline.Identity != commit {
				t.Fatalf("baseline identity = %q, want %q", baseline.Identity, commit)
			}
		})
	}
}

func initBaselineRepo(t *testing.T) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testgit.Init(t, repo)
	return repo
}

func TestGitBaselineKeepsReadingThePinnedCommitWhenTheRefMoves(t *testing.T) {
	repo := initBaselineRepo(t)
	root := filepath.Join(repo, "contract.yaml")
	schema := filepath.Join(repo, "status.json")
	writeBaselineFile(t, root, `openapi: 3.1.0
info: {title: Baseline, version: v1}
paths: {}
components:
  schemas:
    Status: {$ref: './status.json'}
`)
	writeBaselineFile(t, schema, `{"const":"before"}`)
	testgit.Run(t, repo, "add", ".")
	testgit.Run(t, repo, "commit", "-qm", "first")
	commit := testgit.Run(t, repo, "rev-parse", "HEAD")
	testgit.Run(t, repo, "branch", "baseline", commit)
	writeBaselineFile(t, schema, `{"const":"after"}`)
	testgit.Run(t, repo, "commit", "-qam", "second")

	loader := movingBaselineRef{move: func() {
		testgit.Run(t, repo, "update-ref", "refs/heads/baseline", "HEAD")
	}}
	baseline, err := specdiff.LoadBaseline(root, "baseline", loader)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := baseline.Contract.Sources().Bytes(schema)
	if baseline.Identity != commit || !ok || string(got) != `{"const":"before"}` {
		t.Fatalf("baseline %q captured %q, want %q with the original schema", baseline.Identity, got, commit)
	}
}

type movingBaselineRef struct {
	libopenapi.Loader
	move func()
}

func (l movingBaselineRef) LoadFrom(path string, readFile func(string) ([]byte, error)) (*contract.Contract, error) {
	return l.Loader.LoadFrom(path, func(file string) ([]byte, error) {
		data, err := readFile(file)
		if file == path {
			l.move()
		}
		return data, err
	})
}

func TestGitBaselineReportsUnavailableInputsWithoutAnInteractiveFallback(t *testing.T) {
	repo := initBaselineRepo(t)
	candidate := filepath.Join(repo, "contract.yaml")
	writeBaselineFile(t, filepath.Join(repo, "tracked.yaml"), baselineContract)
	testgit.Run(t, repo, "add", ".")
	testgit.Run(t, repo, "commit", "-qm", "baseline")
	writeBaselineFile(t, candidate, baselineContract)

	for _, tc := range []struct {
		name, path, base, diagnostic string
	}{
		{"option-like ref", candidate, "--exec=id", "invalid Git ref"},
		{"unknown ref", candidate, "no-such-baseline-ref", "resolve Git ref"},
		{"untracked root", candidate, "", "file does not exist"},
		{"Git unavailable", candidate, "", "discover Git repository"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "Git unavailable" {
				t.Setenv("PATH", t.TempDir())
			}
			_, err := specdiff.LoadBaseline(tc.path, tc.base, libopenapi.Loader{})
			var failure *specdiff.BaselineError
			if !errors.As(err, &failure) || !failure.FromGit || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("expected a Git baseline failure mentioning %q, got %v", tc.diagnostic, err)
			}
		})
	}
}

func TestGitBaselineRejectsReferencesOutsideTheRepository(t *testing.T) {
	repo := initBaselineRepo(t)
	root := filepath.Join(repo, "contract.yaml")
	outside := t.TempDir()
	relative, err := filepath.Rel(repo, filepath.Join(outside, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeBaselineFile(t, filepath.Join(outside, "status.json"), `{"type":"string"}`)
	writeBaselineFile(t, root, `openapi: 3.1.0
info: {title: Baseline, version: v1}
paths: {}
components:
  schemas:
    Status: {$ref: '`+filepath.ToSlash(relative)+`'}
`)
	testgit.Run(t, repo, "add", ".")
	testgit.Run(t, repo, "commit", "-qm", "baseline")
	_, err = specdiff.LoadBaseline(root, "", libopenapi.Loader{})
	if err == nil || !strings.Contains(err.Error(), "outside the Git repository") {
		t.Fatalf("expected a repository containment error, got %v", err)
	}
}

func TestGitBaselineReadsTrackedFileAndDirectorySymlinks(t *testing.T) {
	repo := initBaselineRepo(t)
	root := filepath.Join(repo, "contracts", "contract.yaml")
	writeBaselineFile(t, root, `openapi: 3.1.0
info: {title: Baseline, version: v1}
paths: {}
components:
  schemas:
    Status: {$ref: './status.json'}
`)
	writeBaselineFile(t, filepath.Join(repo, "schemas", "status.json"), `{"const":"committed"}`)
	testgit.Run(t, repo, "add", ".")
	stageBaselineSymlink(t, repo, "contracts/status.json", "./shared/status.json")
	stageBaselineSymlink(t, repo, "contracts/shared", "../schemas")
	testgit.Run(t, repo, "commit", "-qm", "baseline")
	writeBaselineFile(t, filepath.Join(repo, "contracts", "status.json"), `{"const":"working"}`)
	writeBaselineFile(t, filepath.Join(repo, "schemas", "status.json"), `{"const":"also working"}`)

	baseline, err := specdiff.LoadBaseline(root, "", libopenapi.Loader{})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := baseline.Contract.Sources().Bytes(filepath.Join(repo, "contracts", "status.json"))
	if !ok || string(got) != `{"const":"committed"}` {
		t.Fatalf("expected committed schema at the reference path, got %q", got)
	}
}

func TestGitBaselineUsesThePinnedContractDirectoryLink(t *testing.T) {
	repo := initBaselineRepo(t)
	const committed = `openapi: 3.1.0
info: {title: Baseline, version: v1}
paths: {}
components:
  schemas:
    Status: {$ref: './status.json'}
`
	writeBaselineFile(t, filepath.Join(repo, "api-v1", "contract.yaml"), committed)
	writeBaselineFile(t, filepath.Join(repo, "api-v1", "status.json"), `{"const":"committed"}`)
	writeBaselineFile(t, filepath.Join(repo, "api-v2", "contract.yaml"), baselineContract)
	testgit.Run(t, repo, "add", ".")
	stageBaselineSymlink(t, repo, "api", "api-v1")
	testgit.Run(t, repo, "commit", "-qm", "baseline")

	otherRepo := initBaselineRepo(t)
	writeBaselineFile(t, filepath.Join(otherRepo, "contract.yaml"), baselineContract)
	testgit.Run(t, otherRepo, "add", ".")
	testgit.Run(t, otherRepo, "commit", "-qm", "unrelated")

	alias := filepath.Join(t.TempDir(), "repo-alias")
	if err := os.Symlink(repo, alias); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	link := filepath.Join(repo, "api")
	for name, target := range map[string]string{
		"retargeted": "api-v2",
		"external":   otherRepo,
		"missing":    "missing",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Remove(link); err != nil {
					t.Error(err)
				}
			})
			baseline, err := specdiff.LoadBaseline(filepath.Join(alias, "api", "contract.yaml"), "", libopenapi.Loader{})
			if err != nil {
				t.Fatal(err)
			}
			sources := baseline.Contract.Sources()
			wantRoot := filepath.Join(repo, "api", "contract.yaml")
			wantSchema := filepath.Join(repo, "api", "status.json")
			got, ok := sources.Bytes(wantSchema)
			if sources.Root() != wantRoot || !ok || string(got) != `{"const":"committed"}` {
				t.Fatalf("expected the pinned Contract and reference under api, got %v with schema %q", sources.Paths(), got)
			}
		})
	}
}

func stageBaselineSymlink(t *testing.T, repo, name, target string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "link-target")
	writeBaselineFile(t, file, target)
	blob := testgit.Run(t, repo, "hash-object", "-w", file)
	testgit.Run(t, repo, "update-index", "--add", "--cacheinfo", "120000,"+blob+","+name)
}

func TestGitBaselineRejectsInvalidSymlinkTargets(t *testing.T) {
	for _, tc := range []struct {
		name, target, diagnostic string
	}{
		{"escape", "../contract.yaml", "outside the Git repository"},
		{"absolute", "/contract.yaml", "outside the Git repository"},
		{"loop", "contract.yaml", "symlink loop"},
		{"dangling", "untracked.yaml", "file does not exist"},
		{"invalid", "untracked.yaml\x00", "invalid symlink target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initBaselineRepo(t)
			root := filepath.Join(repo, "contract.yaml")
			writeBaselineFile(t, root, baselineContract)
			writeBaselineFile(t, filepath.Join(repo, "untracked.yaml"), baselineContract)
			stageBaselineSymlink(t, repo, "contract.yaml", tc.target)
			testgit.Run(t, repo, "commit", "-qm", "baseline")

			_, err := specdiff.LoadBaseline(root, "", libopenapi.Loader{})
			if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("expected a symlink diagnostic containing %q, got %v", tc.diagnostic, err)
			}
			if tc.name == "dangling" {
				var loadErr *contract.LoadError
				if !errors.As(err, &loadErr) || !slices.Equal(loadErr.MissingPaths, []string{root}) {
					t.Fatalf("expected the missing Contract source path %q, got %#v", root, loadErr)
				}
			}
		})
	}
}
