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

func TestLoaderLocalReferenceURI(t *testing.T) {
	for _, tc := range []struct {
		name, ref, file, contents string
	}{
		{"empty fragment", "part.yaml#", "part.yaml", "description: OK"},
		{"extensionless JSON", "part#/Member", "part", `{"Member":{"description":"OK"}}`},
		{"extensionless YAML", "part#/Member", "part", "Member: {description: OK}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", tc.ref))
			part := writeFile(t, dir, tc.file, tc.contents)
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if data, ok := c.Sources().Bytes(part); !ok || string(data) != tc.contents {
				t.Fatalf("captured file = %q, present = %t", data, ok)
			}
		})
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

func TestLoaderPreservesLiteralContractExtensions(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "root.yaml", responseContract("3.1.0", "responses.yaml#/Member")+
		"x-instance: {$ref: missing.yaml}\n")
	writeFile(t, dir, "responses.yaml", responseFile("schema.yaml"))
	writeFile(t, dir, "schema.yaml", "properties: {x-member: {$ref: member.yaml}}\n")
	member := writeFile(t, dir, "member.yaml", "type: string\n")
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Sources().Bytes(member); !ok {
		t.Fatalf("expected x-member's dependency, got %v", c.Sources().Paths())
	}
}

func TestLoaderPreservesLiteralSchemaReferences(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			root := writeFile(t, dir, "contract.yaml", responseContract(version, "responses.yaml#/Member"))
			writeFile(t, dir, "responses.yaml", responseFile("schema.json"))
			schema := `{
  "properties": {
    "default": {"$ref": "values.json"},
    "example": {"$ref": "values.json"},
    "enum": {"$ref": "values.json"}
  },
  "default": {"$ref": "urn:literal:default"},
  "enum": [{"nested": {"$ref": "urn:literal:enum"}}],
  "example": {"$ref": "urn:literal:example"}`
			if version == "3.1.0" {
				schema += `,
  "const": {"$ref": "urn:literal:const"},
  "examples": [{"$ref": "urn:literal:examples"}]`
			}
			schema += "\n}"
			schemaPath := writeFile(t, dir, "schema.json", schema)
			values := writeFile(t, dir, "values.json", `{"type":"string"}`)
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if paths := c.Sources().Paths(); len(paths) != 4 || !slices.Contains(paths, values) {
				t.Fatalf("expected only the real dependencies, got %v", paths)
			}
			if data, ok := c.Sources().Bytes(schemaPath); !ok || string(data) != schema {
				t.Fatalf("captured schema changed: %q", data)
			}
		})
	}
}

func TestLoaderResolvesExternalSchemaNamedDefault(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", "responses.yaml#/Member"))
	writeFile(t, dir, "responses.yaml", responseFile("schemas.yaml#/default"))
	writeFile(t, dir, "schemas.yaml", `default: {$ref: value.json}`)
	value := writeFile(t, dir, "value.json", `{"type":"string"}`)
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Sources().Bytes(value); !ok {
		t.Fatalf("expected schema's dependency, got %v", c.Sources().Paths())
	}
}

func TestLoaderCapturesDependenciesOfKeywordNamedEntries(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for _, tc := range []struct {
			name, rootRef, contents, bridge string
		}{
			{"same file", "schema.yaml#/Member", responseFile("#/default") + "default: {$ref: leaf.yaml}\n", ""},
			{"other file", "schema.yaml#/Member", responseFile("bridge.yaml") + "default: {$ref: leaf.yaml}\n", "$ref: 'schema.yaml#/default'\n"},
			{"example", "response.yaml#/Member", "example: {properties: {member: {$ref: leaf.yaml}}}\n", ""},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				root := writeFile(t, dir, "root.yaml", responseContract(version, tc.rootRef))
				writeFile(t, dir, "schema.yaml", tc.contents)
				if tc.name == "example" {
					writeFile(t, dir, "response.yaml", responseFile("schema.yaml#/example"))
				}
				if tc.bridge != "" {
					writeFile(t, dir, "bridge.yaml", tc.bridge)
				}
				leaf := filepath.Join(dir, "leaf.yaml")
				_, err := (libopenapi.Loader{}).Load(root)
				var loadError *contract.LoadError
				if !errors.As(err, &loadError) || !slices.Equal(loadError.MissingPaths, []string{leaf}) {
					t.Errorf("expected typed error for missing leaf, got %#v (%v)", loadError, err)
				}
				want := "type: string\n"
				writeFile(t, dir, "leaf.yaml", want)
				c, err := (libopenapi.Loader{}).Load(root)
				if err != nil {
					t.Fatal(err)
				}
				if got, ok := c.Sources().Bytes(leaf); !ok || string(got) != want {
					t.Fatalf("captured leaf = %q, present = %t", got, ok)
				}
			})
		}
	}
}

func TestLoaderCapturesDependenciesOfExternalPointerTargets(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for _, tc := range []struct{ pointer, schema string }{
			{"/example", `example:
  type: object
  properties:
    member: {$ref: leaf.yaml}
properties:
  type: string
`},
			{"/Folder/example", `Folder:
  example:
    properties:
      member: {$ref: leaf.yaml}
  default: {$ref: 'urn:literal:unused'}
`},
		} {
			t.Run(version+tc.pointer, func(t *testing.T) {
				dir := t.TempDir()
				root := writeFile(t, dir, "root.yaml", responseContract(version, "response.yaml#/Member"))
				writeFile(t, dir, "response.yaml", responseFile("schema.yaml#"+tc.pointer))
				writeFile(t, dir, "schema.yaml", tc.schema)
				leaf := filepath.Join(dir, "leaf.yaml")
				_, err := (libopenapi.Loader{}).Load(root)
				var loadError *contract.LoadError
				if !errors.As(err, &loadError) || !slices.Equal(loadError.MissingPaths, []string{leaf}) {
					t.Errorf("expected typed error for missing leaf, got %#v (%v)", loadError, err)
				}
				writeFile(t, dir, "leaf.yaml", "type: string\n")
				c, err := (libopenapi.Loader{}).Load(root)
				if err != nil {
					t.Fatal(err)
				}
				if data, ok := c.Sources().Bytes(leaf); !ok || string(data) != "type: string\n" {
					t.Fatalf("expected captured leaf, got %v", c.Sources().Paths())
				}
			})
		}
	}
}

func TestLoaderCapturesDependenciesOfLaterPointerTargets(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			root := writeFile(t, dir, "root.yaml", responseContract(version, "catalog.yaml#/First")+`  /second:
    get:
      responses:
        '200': {$ref: second.yaml}
`)
			writeFile(t, dir, "catalog.yaml", `First:
  description: OK
Folder:
  example:
    properties:
      member: {$ref: leaf.yaml}
`)
			writeFile(t, dir, "second.yaml", `description: OK
content:
  application/json:
    schema: {$ref: 'catalog.yaml#/Folder/example'}
`)
			leaf := filepath.Join(dir, "leaf.yaml")
			_, err := (libopenapi.Loader{}).Load(root)
			var loadError *contract.LoadError
			if !errors.As(err, &loadError) || !slices.Equal(loadError.MissingPaths, []string{leaf}) {
				t.Errorf("expected typed error for missing leaf, got %#v (%v)", loadError, err)
			}
			want := "type: string\n"
			writeFile(t, dir, "leaf.yaml", want)
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := c.Sources().Bytes(leaf); !ok || string(got) != want {
				t.Fatalf("captured leaf = %q, present = %t", got, ok)
			}
		})
	}
}

func TestLoaderCapturesDependenciesOfSameDocumentPointerTargets(t *testing.T) {
	for _, tc := range []struct {
		name, rootRef, rootSuffix, external string
	}{
		{"root", "#/components/responses/Member", `components:
  responses:
    Member:
      description: OK
      content:
        application/json:
          schema: {$ref: '#/components/schemas/Folder/example'}
  schemas:
    Folder:
      example:
        properties:
          member: {$ref: leaf.yaml}
`, ""},
		{"external", "response.yaml#/Member", "", responseFile("#/Folder/example") + `Folder:
  example:
    properties:
      member: {$ref: leaf.yaml}
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root := writeFile(t, dir, "root.yaml", responseContract("3.1.0", tc.rootRef)+tc.rootSuffix)
			if tc.external != "" {
				writeFile(t, dir, "response.yaml", tc.external)
			}
			leaf := writeFile(t, dir, "leaf.yaml", "type: string\n")
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := c.Sources().Bytes(leaf); !ok {
				t.Fatalf("expected captured leaf, got %v", c.Sources().Paths())
			}
		})
	}
}

func TestLoaderResolvesLocalSchemaAnchors(t *testing.T) {
	for _, tc := range []struct {
		name, reference, schema string
	}{
		{"external root", "values.json#item", `{"$anchor":"item","type":"string"}`},
		{"external nested", "values.json#item", `{"$defs":{"a/b~c":{"$anchor":"item","type":"string"}}}`},
		{"same document", "#item", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			input := responseContract("3.1.0", "responses.yaml#/Member") + `components:
  schemas:
    Test:
      $ref: ` + fmt.Sprintf("%q", tc.reference) + `
    Anchored:
      $anchor: item
      type: string
`
			root := writeFile(t, dir, "contract.yaml", input)
			writeFile(t, dir, "responses.yaml", "Member: {description: OK}")
			if tc.schema != "" {
				writeFile(t, dir, "values.json", tc.schema)
			}
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if tc.schema != "" {
				if data, ok := c.Sources().Bytes(filepath.Join(dir, "values.json")); !ok || string(data) != tc.schema {
					t.Fatalf("captured schema = %q, present = %t", data, ok)
				}
			}
		})
	}
}

func TestLoaderReportsOnlyMissingSchemaAnchorFile(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", "responses.yaml#/Member"))
	writeFile(t, dir, "responses.yaml", responseFile("missing.json#item"))
	_, err := (libopenapi.Loader{}).Load(root)
	var loadError *contract.LoadError
	if !errors.As(err, &loadError) || !slices.Equal(loadError.MissingPaths, []string{filepath.Join(dir, "missing.json")}) {
		t.Fatalf("expected only the missing anchored file, got %#v (%v)", loadError, err)
	}
}

func TestLoaderReportsMissingFilesAlongsideMissingSchemaAnchor(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "root.yaml", responseContract("3.1.0", "missing-response.yaml#/Member")+`components:
  schemas:
    A: {$ref: missing-schema.yaml}
    B: {$ref: 'missing-anchor.json#item'}
`)
	_, err := (libopenapi.Loader{}).Load(root)
	var loadError *contract.LoadError
	want := []string{
		filepath.Join(dir, "missing-anchor.json"),
		filepath.Join(dir, "missing-response.yaml"),
		filepath.Join(dir, "missing-schema.yaml"),
	}
	if !errors.As(err, &loadError) || !slices.Equal(loadError.MissingPaths, want) {
		t.Fatalf("expected all missing dependency files, got %#v (%v)", loadError, err)
	}
}

func TestLoaderResolvesAnchorsWithinSchemaIDs(t *testing.T) {
	dir := t.TempDir()
	root := writeFile(t, dir, "contract.yaml", responseContract("3.1.0", "responses.yaml#/Member"))
	writeFile(t, dir, "responses.yaml", responseFile("values.yaml"))
	writeFile(t, dir, "values.yaml", `
$id: values.yaml
$defs:
  First:
    $id: first.yaml
    $defs:
      Item: {$anchor: item, $ref: first-target.yaml}
    properties:
      value: {$ref: '#item'}
  Second:
    $id: second.yaml
    $defs:
      Item: {$anchor: item, $ref: second-target.yaml}
    properties:
      value: {$ref: '#item'}
`)
	first := writeFile(t, dir, "first-target.yaml", `type: string`)
	second := writeFile(t, dir, "second-target.yaml", `type: integer`)
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if paths := c.Sources().Paths(); !slices.Contains(paths, first) || !slices.Contains(paths, second) {
		t.Fatalf("anchors did not resolve within both schema IDs: %v", paths)
	}
}

func TestLoaderResolvesEmbeddedSchemaIDs(t *testing.T) {
	for name, ref := range map[string]string{
		"pointer": "embedded.yaml#/$defs/a~1b%20c",
		"anchor":  "embedded.yaml#item",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			root := writeFile(t, dir, "root.yaml", responseContract("3.1.0", "response.yaml#/Member"))
			writeFile(t, dir, "response.yaml", responseFile("schema.yaml"))
			writeFile(t, dir, "schema.yaml", `$id: schema.yaml
type: object
$defs:
  embedded:
    $id: embedded.yaml
    $defs:
      a/b c: {$anchor: item, $ref: item.yaml}
    properties:
      nested: {$ref: '#/$defs/a~1b%20c'}
properties:
  value: {$ref: '`+ref+`'}
`)
			item := writeFile(t, dir, "item.yaml", "type: string\n")
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := c.Sources().Bytes(item); !ok || len(c.Sources().Paths()) != 4 {
				t.Fatalf("expected embedded schema's physical dependencies, got %v", c.Sources().Paths())
			}
		})
	}
}

func TestLoaderResolvesResourcesInExternalPointerTarget(t *testing.T) {
	for name, ref := range map[string]string{
		"pointer": "embedded.yaml#/$defs/Item",
		"anchor":  "embedded.yaml#item",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			root := writeFile(t, dir, "root.yaml", responseContract("3.1.0", "response.yaml#/Member"))
			writeFile(t, dir, "response.yaml", responseFile("schema.yaml#/Folder/example"))
			writeFile(t, dir, "schema.yaml", `Folder:
  example:
    $defs:
      embedded:
        $id: embedded.yaml
        $defs:
          Item: {$anchor: item, $ref: item.yaml}
    properties:
      value: {$ref: '`+ref+`'}
`)
			item := writeFile(t, dir, "item.yaml", "type: string\n")
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := c.Sources().Bytes(item); !ok || len(c.Sources().Paths()) != 4 {
				t.Fatalf("expected embedded schema's physical dependencies, got %v", c.Sources().Paths())
			}
		})
	}
}

func TestLoaderResolvesScalarReferenceAlias(t *testing.T) {
	dir := t.TempDir()
	input := strings.Replace(responseContract("3.1.0", "target"), `$ref: "target"`, `$ref: *response`, 1)
	input = strings.Replace(input, "paths:", "x-response: &response responses.yaml#/Member\npaths:", 1)
	root := writeFile(t, dir, "contract.yaml", input)
	part := writeFile(t, dir, "responses.yaml", "Member: {description: OK}")
	c, err := (libopenapi.Loader{}).Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Sources().Bytes(part); !ok {
		t.Fatalf("expected the resolved alias dependency, got %v", c.Sources().Paths())
	}
}

func TestLoaderResolvesSharedAliasWithinEachSchemaBase(t *testing.T) {
	for _, use := range []string{"*value", "{<<: *value}"} {
		t.Run(use, func(t *testing.T) {
			dir := t.TempDir()
			input := responseContract("3.1.0", "responses.yaml#/Member") + fmt.Sprintf(`components:
  schemas:
    First:
      $id: first/root.json
      properties:
        value: &value {$ref: target.json}
    Second:
      $id: second/root.json
      properties:
        value: %s
`, use)
			root := writeFile(t, dir, "contract.yaml", input)
			writeFile(t, dir, "responses.yaml", "Member: {description: OK}")
			first := writeFile(t, dir, "first/target.json", `{"type":"string"}`)
			second := writeFile(t, dir, "second/target.json", `{"type":"integer"}`)
			c, err := (libopenapi.Loader{}).Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if paths := c.Sources().Paths(); !slices.Contains(paths, first) || !slices.Contains(paths, second) {
				t.Fatalf("shared reference did not resolve against both bases: %v", paths)
			}
		})
	}
}

func TestLoaderBoundsYAMLAliasExpansion(t *testing.T) {
	dir := t.TempDir()
	input := "openapi: 3.1.0\ninfo: {title: Alias, version: '1'}\npaths: {}\nx-0: &level0 [value]\n"
	for i := 1; i <= 5; i++ {
		prev := fmt.Sprintf("*level%d, ", i-1)
		input += fmt.Sprintf("x-%d: &level%d [%s]\n", i, i, strings.Repeat(prev, 10))
	}
	root := writeFile(t, dir, "contract.yaml", input)
	_, err := (libopenapi.Loader{}).Load(root)
	var loadError *contract.LoadError
	if !errors.As(err, &loadError) || !strings.Contains(err.Error(), "excessive aliasing") {
		t.Fatalf("expected a bounded alias expansion error, got %v", err)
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
