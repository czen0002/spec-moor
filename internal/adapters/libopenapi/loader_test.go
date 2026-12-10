package libopenapi_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/contract"
)

func TestLoaderCapturesReferencedFiles(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"contract.yaml", "parameters.yaml", "responses.yaml", "schemas.json"} {
				data, err := os.ReadFile(filepath.Join("../../../testdata/contracts", version, "v1", name))
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, dir, name, string(data))
			}
			root := filepath.Join(dir, "contract.yaml")
			writeFile(t, dir, "unreferenced.yaml", "invalid: [")
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := c.ResolveOperation("PUT /members/{id}"); !ok {
				t.Fatal("failed to index updateMember")
			}
			want := []string{root, filepath.Join(dir, "parameters.yaml"), filepath.Join(dir, "responses.yaml"), filepath.Join(dir, "schemas.json")}
			bundle := c.Sources()
			if bundle.Root() != root || !slices.Equal(bundle.Paths(), want) {
				t.Fatalf("source bundle root = %q, paths = %v", bundle.Root(), bundle.Paths())
			}
			for _, path := range want {
				before, err := os.ReadFile(filepath.Join("../../../testdata/contracts", version, "v1", filepath.Base(path)))
				if err != nil {
					t.Fatal(err)
				}
				captured, _ := bundle.Bytes(path)
				if !bytes.Equal(captured, before) {
					t.Errorf("capture differs from input %s", path)
				}
				onDisk, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(onDisk, before) {
					t.Errorf("input changed on disk %s, error %v", path, err)
				}
			}

			schema := filepath.Join(dir, "schemas.json")
			data, _ := bundle.Bytes(schema)
			data[0] ^= 1
			prior, _ := bundle.Bytes(schema)
			if bytes.Equal(data, prior) {
				t.Fatal("mutating returned bytes changed the capture")
			}
			writeFile(t, dir, "schemas.json", string(prior)+"\n")
			next, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if next.Sources().Digest() == bundle.Digest() {
				t.Fatal("editing a dependency left the digest unchanged")
			}
			stillCaptured, _ := bundle.Bytes(schema)
			if !bytes.Equal(prior, stillCaptured) {
				t.Fatal("editing disk changed the prior capture")
			}
		})
	}
}

func TestLoaderNestedLocalReferences(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "root/contract.yaml", responseContract("3.1.0", "../parts/responses.yaml#/Member"))
	writeFile(t, dir, "parts/responses.yaml", responseFile("models/schema.json#/Member"))
	want := writeFile(t, dir, "parts/models/schema.json", `{"Member":{"type":"string"}}`)
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Sources().Bytes(want); !ok {
		t.Fatalf("nested dependency missing from %v", c.Sources().Paths())
	}
}

func TestLoaderResolvesOverlappingDirectoryNames(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", "parts/responses.yaml#/Member"))
	writeFile(t, dir, "parts/responses.yaml", responseFile("parts/schema.json#/Member"))
	writeFile(t, dir, "parts/schema.json", "decoy: true")
	want := writeFile(t, dir, "parts/parts/schema.json", `{"Member":{"type":"string"}}`)
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Sources().Paths(); !slices.Contains(got, want) || len(got) != 3 {
		t.Fatalf("captured %v, expected the exact document-relative dependency", got)
	}
}

func TestLoaderPreservesLiteralExampleReferences(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", "responses.yaml#/Member"))
	writeFile(t, dir, "responses.yaml", `Member:
  description: OK
  content:
    application/json:
      example: {label: example, $ref: 'urn:example:direct'}
      examples:
        some:
          value:
            nested: {$ref: 'https://example.invalid/literal'}
`)
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Sources().Paths(); len(got) != 2 {
		t.Fatalf("example payload referenced files: %v", got)
	}
}

func TestLoaderReportsMissingDependencyEvenWithSameNameInRoot(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", "parts/responses.yaml#/Member"))
	writeFile(t, dir, "parts/responses.yaml", responseFile("schema.json#/Member"))
	writeFile(t, dir, "schema.json", `{"Member":{"type":"string"}}`)
	_, err := (libopenapi.Loader{}).Load(root)
	var loadError *contract.LoadError
	if !errors.As(err, &loadError) || !slices.Equal(loadError.MissingPaths, []string{filepath.Join(dir, "parts", "schema.json")}) {
		t.Fatalf("expected only the attempted missing nested path, got %#v (%v)", loadError, err)
	}
}

func TestLoaderRejectsUnsupportedReferencesAndVersion(t *testing.T) {
	dir := t.TempDir()
	target := writeFile(t, dir, "responses.yaml", "Member:\n  description: OK\n")
	for _, ref := range []string{"https://example.invalid/ref.yaml", "//example.invalid/ref.yaml", "file:" + filepath.ToSlash(target), "urn:example:responses"} {
		t.Run(ref, func(t *testing.T) {
			root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", ref+"#/Member"))
			_, err := (libopenapi.Loader{}).Load(root)
			if err == nil || !strings.Contains(err.Error(), "non-local") {
				t.Fatalf("expected a non-local reference error, got %v", err)
			}
		})
	}
	root := writeFile(t, dir, "contract.yaml", "swagger: '2.0'\ninfo: {title: Old, version: '1'}\npaths: {}\n")
	if _, err := (libopenapi.Loader{}).Load(root); err == nil || !strings.Contains(err.Error(), "2.0") {
		t.Fatalf("expected a version error, got %v", err)
	}
}

func responseContract(version, ref string) string {
	return fmt.Sprintf(`openapi: %s
info: {title: Members, version: '1'}
paths:
  /members:
    get:
      operationId: listMembers
      responses:
        '200':
          $ref: %q
`, version, ref)
}

func responseFile(ref string) string {
	return fmt.Sprintf(`Member:
  description: OK
  content:
    application/json:
      schema:
        $ref: %q
`, ref)
}

func writeFile(t *testing.T, dir, name, data string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
