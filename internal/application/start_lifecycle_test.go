package application

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/watch"
)

func TestCandidateReleasesCompiledContractOnStartupFailure(t *testing.T) {
	const c = `openapi: 3.1.0
info: {title: Candidate, version: '1'}
paths:
  /items:
    get:
      operationId: items
      responses:
        '200': {description: OK}
`
	for _, tc := range []struct {
		name, rules, want string
		failCompile       bool
	}{
		{"partial compile", "", "compile interrupted", true},
		{"invalid Rules", "rules: invalid\n", "rules", false},
		{"rejected candidate", "version: 1\nrules: [{id: orphan, enabled: true, operationId: missing, response: {status: 200}}]\n", "Reconciliation found 1 conflict", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "rules"), 0o700); err != nil {
				t.Fatal(err)
			}
			for path, data := range map[string]string{
				"service.yaml":      "version: 1\ncontract: contract.yaml\nserver: {port: 0}\n",
				"contract.yaml":     c,
				"rules/sample.yaml": tc.rules,
			} {
				if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			releases := 0
			compile := func(path string, capture *inputs.Capture) (*contract.Contract, libopenapi.CompiledContract, func(), error) {
				compiled, validator, release, err := (libopenapi.Loader{}).CompileInputs(path, capture)
				if err != nil {
					t.Fatal(err)
				}
				if tc.failCompile {
					err = errors.New("compile interrupted")
				}
				return compiled, validator, func() {
					releases++
					release()
				}, err
			}
			err := start(t.Context(), StartOptions{ConfigDir: dir}, func(Event) { t.Error("failed candidate emitted an event") }, compile, func() (reloadWatcher, error) { return watch.New() })
			if err == nil || !strings.Contains(err.Error(), tc.want) || releases != 1 {
				t.Fatalf("startup failed with %v and %d releases, want %q and one release", err, releases, tc.want)
			}
		})
	}
}

func TestStartRejectsInvalidValidationMode(t *testing.T) {
	err := Start(t.Context(), StartOptions{Mode: "strcit"}, nil)
	if err == nil || !strings.Contains(err.Error(), "invalid validation mode") {
		t.Fatalf("Start error = %v, want invalid validation mode", err)
	}
}
