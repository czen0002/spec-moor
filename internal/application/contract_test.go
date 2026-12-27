package application

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/inputs"
)

const flightServiceExample = "../../testdata/e2e/flight-service"

func TestContractOwnership(t *testing.T) {
	t.Run("explicit Contract bypasses malformed Service", func(t *testing.T) {
		root := copyContractOwnershipExample(t, flightServiceExample)
		writeContractOwnershipFile(t, filepath.Join(root, ".specmoor", "service.yaml"), "contract: [\n")
		before := contractOwnershipTree(t, root)

		got, err := openContract(Input{StartDir: root, ContractPath: filepath.Join(root, "openapi", "api.yaml")})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(got.Close)
		title := got.Contract.Title()
		if title != "Flight Booking Service" || len(got.Contract.Sources().Paths()) != 2 {
			t.Fatalf("loaded Contract title = %q, sources = %v", title, got.Contract.Sources().Paths())
		}
		if got.Config.Directory != "" || got.Config.Validation != (config.Validation{Mode: config.Strict, Security: "presence"}) ||
			got.Config.Generation != (config.Generation{MaxRetries: 3}) {
			t.Fatalf("standalone settings = %+v", got.Config)
		}
		got.Close()
		if !maps.Equal(before, contractOwnershipTree(t, root)) {
			t.Fatal("opening the Contract changed the example tree")
		}
	})

	t.Run("OpenAPI 3.1 local references without a Service", func(t *testing.T) {
		root := copyContractOwnershipExample(t, "../../testdata/contracts/3.1.0/v1")
		before := contractOwnershipTree(t, root)
		t.Chdir(root)
		got, err := openContract(Input{StartDir: filepath.Join(root, "unused"), ContractPath: "contract.yaml"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(got.Close)
		if _, ok := got.Contract.OperationByID("listMembers"); !ok || len(got.Contract.Sources().Paths()) != 4 {
			t.Fatalf("listMembers or local sources missing: %v", got.Contract.Sources().Paths())
		}
		if !maps.Equal(before, contractOwnershipTree(t, root)) {
			t.Fatal("opening the Contract changed the example tree")
		}
	})

	t.Run("Service settings load without Rules or Fixtures", func(t *testing.T) {
		root := copyContractOwnershipExample(t, flightServiceExample)
		dir := filepath.Join(root, ".specmoor")
		writeContractOwnershipFile(t, filepath.Join(dir, "rules", "bookings.yaml"), "rules: [\n")
		writeContractOwnershipFile(t, filepath.Join(dir, "service.yaml"), `version: 1
contract: ../openapi/api.yaml
validation: {mode: warning, security: "off"}
generation: {seed: 0, ignoreExamples: false, maxRetries: 0}
operations:
  "POST /bookings": {validationMode: disabled}
  missing: {validationMode: strict}
`)
		for _, in := range []Input{{StartDir: filepath.Join(root, "openapi")}, {StartDir: root, ConfigDir: ".specmoor"}} {
			got, err := openContract(in)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(got.Close)
			if got.Config.Validation != (config.Validation{Mode: config.Warning, Security: "off"}) ||
				got.Config.Generation != (config.Generation{}) ||
				got.OperationModes["createBooking"] != config.Disabled || len(got.Warnings) != 1 ||
				!strings.Contains(got.Warnings[0], "missing") {
				t.Fatalf("Service settings = %+v, modes = %v, warnings = %v", got.Config, got.OperationModes, got.Warnings)
			}
		}
		if service, err := LoadService(root, ""); err == nil || !strings.Contains(err.Error(), "bookings.yaml") {
			if service != nil {
				service.Close()
			}
			t.Fatalf("full Service error = %v, want malformed Rule error", err)
		}
	})

	t.Run("selectors conflict before loading either input", func(t *testing.T) {
		root := t.TempDir()
		_, err := openContract(Input{StartDir: root, ConfigDir: "missing-config", ContractPath: filepath.Join(root, "missing.yaml")})
		if err == nil || !strings.Contains(err.Error(), "Contract") || !strings.Contains(err.Error(), "config") || !strings.Contains(err.Error(), "together") {
			t.Fatalf("load error = %v, want conflicting selectors", err)
		}
	})

	t.Run("remote reference is rejected", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "contract.yaml")
		writeContractOwnershipFile(t, path, `openapi: 3.1.0
info: {title: Remote, version: '1'}
paths:
  /items:
    get:
      responses:
        '200':
          $ref: 'https://example.invalid/responses.yaml#/Item'
`)
		_, err := openContract(Input{ContractPath: path})
		if err == nil || !strings.Contains(err.Error(), "non-local") {
			t.Fatalf("load error = %v, want non-local reference error", err)
		}
	})

	t.Run("release after a successful compile", func(t *testing.T) {
		root := copyContractOwnershipExample(t, flightServiceExample)
		cfg, err := resolveInput(Input{ContractPath: filepath.Join(root, "openapi", "api.yaml")})
		if err != nil {
			t.Fatal(err)
		}
		var compiles, releases int
		got, err := compileCapabilities(cfg, countContractCompiles(&compiles, &releases), nil)
		if err != nil {
			t.Fatal(err)
		}
		title := got.Contract.Title()
		if compiles != 1 || releases != 0 {
			t.Fatalf("before closing: compiles = %d, releases = %d", compiles, releases)
		}
		got.Close()
		got.Close()
		if title == "" || releases != 1 {
			t.Fatalf("after closing: title = %q, releases = %d", title, releases)
		}
	})

	t.Run("release when two aliases resolve to one Operation", func(t *testing.T) {
		root := copyContractOwnershipExample(t, flightServiceExample)
		dir := filepath.Join(root, ".specmoor")
		writeContractOwnershipFile(t, filepath.Join(dir, "service.yaml"), `version: 1
contract: ../openapi/api.yaml
operations:
  createBooking: {validationMode: strict}
  "POST /bookings": {validationMode: strict}
`)
		cfg, err := resolveInput(Input{StartDir: root})
		if err != nil {
			t.Fatal(err)
		}
		var compiles, releases int
		_, err = compileCapabilities(cfg, countContractCompiles(&compiles, &releases), nil)
		if err == nil || !strings.Contains(err.Error(), "createBooking") || !strings.Contains(err.Error(), "POST /bookings") {
			t.Fatalf("load error = %v, want duplicate Operation aliases", err)
		}
		if compiles != 1 || releases != 1 {
			t.Fatalf("after duplicate override: compiles = %d, releases = %d", compiles, releases)
		}
	})
}

func countContractCompiles(compiles, releases *int) compileContract {
	return func(path string, capture *inputs.Capture) (*contract.Contract, libopenapi.CompiledContract, func(), error) {
		(*compiles)++
		compiled, validator, release, err := (libopenapi.Loader{}).CompileInputs(path, capture)
		if release != nil {
			releaseContract := release
			release = func() {
				(*releases)++
				releaseContract()
			}
		}
		return compiled, validator, release, err
	}
}

func copyContractOwnershipExample(t *testing.T, example string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(example)); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeContractOwnershipFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contractOwnershipTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	example := os.DirFS(root)
	err := fs.WalkDir(example, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			files[path+"/"] = ""
			return nil
		}
		data, err := fs.ReadFile(example, path)
		if err != nil {
			return err
		}
		files[path] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
