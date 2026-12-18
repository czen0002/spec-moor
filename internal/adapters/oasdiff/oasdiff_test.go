package oasdiff_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/adapters/oasdiff"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
)

func TestCompareSkipsEqualDigests(t *testing.T) {
	// A parser would reject these bytes. Equal captures do not require parsing.
	root := filepath.Join(t.TempDir(), "contract.yaml")
	capture := contract.NewSourceBundle(root, map[string][]byte{root: []byte("invalid: [")})
	var differ specdiff.Differ = oasdiff.Differ{}
	report, err := differ.Compare(capture, capture)
	if err != nil || len(report.Changes) != 0 || report.BreakingCount != 0 {
		t.Fatalf("unchanged captures = %+v, %v", report, err)
	}
}

func TestCompareCapturedSharedSchemaChanges(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			baseSchema := filepath.Join(dir, "baseline", "parts", "shared schema.json")
			revisionSchema := filepath.Join(dir, "candidate", "parts", "shared schema.json")
			base := captureSharedSchema(t, version, baseSchema, fmt.Sprintf(sharedSchema, `"type": "string"`))
			revision := captureSharedSchema(t, version, revisionSchema, "\n"+fmt.Sprintf(sharedSchema, `"type": "integer"`))
			if base.Digest() == revision.Digest() {
				t.Fatal("changed captures have the same digest")
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}

			report := compare(t, base, revision)
			var anchors []string
			for _, change := range report.Changes {
				if change.Code != "response-property-type-changed" {
					continue
				}
				anchors = append(anchors, change.OperationAnchors...)
				wantBase := specdiff.SourceLocation{SpecFile: baseSchema, SpecLine: 6, SpecColumn: 9}
				wantRevision := specdiff.SourceLocation{SpecFile: revisionSchema, SpecLine: 7, SpecColumn: 9}
				if !change.Breaking || !reflect.DeepEqual(change.BaseLocation, &wantBase) ||
					!reflect.DeepEqual(change.RevisionLocation, &wantRevision) {
					t.Errorf("shared schema change has wrong classification or locations: %+v", change)
				}
			}
			if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) || report.BreakingCount != 2 {
				t.Fatalf("affected Operations = %v, breaking count = %d, changes = %+v", anchors, report.BreakingCount, report.Changes)
			}
			if again := compare(t, base, revision); !reflect.DeepEqual(report, again) {
				t.Fatalf("repeated comparison changed the report: %+v vs %+v", report, again)
			}
		})
	}
}

const sharedSchema = `{
  "Shared": {
    "type": "object",
    "properties": {
      "value": {
        %s
      }
    }
  }
}
`

const sharedSchemaContract = `openapi: %s
info: {title: Shared, version: "1"}
paths:
  /alpha:
    get:
      operationId: readAlpha
      responses:
        "200":
          $ref: responses.yaml#/Shared
  /beta:
    get:
      responses:
        "200":
          $ref: responses.yaml#/Shared
`

func captureSharedSchema(t *testing.T, version, path, schema string) contract.SourceBundle {
	t.Helper()
	root := filepath.Join(filepath.Dir(filepath.Dir(path)), "openapi", "contract.yaml")
	writeFile(t, root, fmt.Sprintf(sharedSchemaContract, version))
	writeFile(t, filepath.Join(filepath.Dir(root), "responses.yaml"), `Shared:
  description: OK
  content:
    application/json:
      schema:
        $ref: ../parts/shared%20schema.json#/Shared
`)
	writeFile(t, path, schema)
	return capture(t, root)
}

func capture(t *testing.T, path string) contract.SourceBundle {
	t.Helper()
	c, err := (libopenapi.Loader{}).Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Sources()
}

func compare(t *testing.T, base, revision contract.SourceBundle) specdiff.Report {
	t.Helper()
	report, err := (oasdiff.Differ{}).Compare(base, revision)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCompareIsolatedResponseEnumNarrowing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string", "enum": ["active", "archived"]`))
	identical := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string", "enum": ["active", "archived"]`))
	if base.Digest() != identical.Digest() {
		t.Fatal("recapturing the same files changed the digest")
	}
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "string", "enum": ["active"]`))
	revision := capture(t, base.Root())
	if base.Digest() == revision.Digest() {
		t.Fatal("editing only the referenced schema did not change the digest")
	}

	report := compare(t, base, revision)
	var anchors []string
	for _, change := range report.Changes {
		if change.Code != "response-property-enum-value-removed" {
			continue
		}
		anchors = append(anchors, change.OperationAnchors...)
		wantBase := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 46}
		wantRevision := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 27}
		if change.Breaking || !reflect.DeepEqual(change.BaseLocation, wantBase) ||
			!reflect.DeepEqual(change.RevisionLocation, wantRevision) || !strings.Contains(change.Summary, "archived") {
			t.Errorf("enum change = %+v", change)
		}
	}
	if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) || report.BreakingCount != 0 {
		t.Fatalf("affected Operations = %v, breaking count = %d, changes = %+v", anchors, report.BreakingCount, report.Changes)
	}
}

func TestCompareReportsStructuralOperationChange(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	writeFile(t, root, operationContract("description: Before"))
	base := capture(t, root)
	writeFile(t, root, operationContract("description: After"))
	revision := capture(t, root)

	report := compare(t, base, revision)
	if len(report.Changes) != 1 || report.BreakingCount != 0 {
		t.Fatalf("structural report = %+v", report)
	}
	change := report.Changes[0]
	if change.Code != "operation-description-changed" || !slices.Equal(change.OperationAnchors, []string{"GET /members"}) ||
		change.BaseLocation == nil || change.RevisionLocation == nil ||
		change.BaseLocation.SpecFile != root || change.RevisionLocation.SpecFile != root ||
		change.BaseLocation.SpecLine != 7 || change.RevisionLocation.SpecLine != 7 ||
		change.BaseLocation.SpecColumn != 7 || change.RevisionLocation.SpecColumn != 7 {
		t.Fatalf("structural change = %+v", change)
	}
}

func operationContract(field string) string {
	return fmt.Sprintf(`openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members:
    # public Operation
    get:
      %s
      responses:
        "200": {description: OK}
`, field)
}

func TestCompareRetainsRemovedOperations(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	writeFile(t, root, `openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members:
    get:
      operationId: listMembers
      responses:
        "200": {description: OK}
    post:
      operationId: createMember
      responses:
        "200": {description: OK}
  /legacy:
    delete:
      responses:
        "200": {description: OK}
`)
	base := capture(t, root)
	writeFile(t, root, operationContract("operationId: listMembers"))
	report := compare(t, base, capture(t, root))

	want := []specdiff.RemovedOperation{
		{Anchor: "DELETE /legacy", Method: "DELETE", Path: "/legacy"},
		{Anchor: "createMember", Method: "POST", Path: "/members"},
	}
	if !slices.Equal(report.RemovedOperations, want) || report.BreakingCount != 2 {
		t.Fatalf("removed Operations = %+v, changes = %+v", report.RemovedOperations, report.Changes)
	}
	for _, change := range report.Changes {
		if !change.Breaking {
			continue
		}
		if !strings.Contains(change.Summary, "Operation removed") {
			t.Errorf("removed Operation summary = %q", change.Summary)
		}
		if change.BaseLocation == nil || change.BaseLocation.SpecFile != root || change.RevisionLocation != nil {
			t.Errorf("removed Operation change = %+v", change)
		}
	}
}

func TestCompareReportsDescriptionAlongsideEnumNarrowing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string", "enum": ["active", "archived"]`))
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "string", "enum": ["active"]`))
	root := fmt.Sprintf(sharedSchemaContract, "3.1.0")
	writeFile(t, base.Root(), strings.Replace(root, "operationId: readAlpha", "operationId: readAlpha\n      description: Read the current Alpha", 1))
	report := compare(t, base, capture(t, base.Root()))

	var codes []string
	for _, change := range report.Changes {
		if slices.Contains(change.OperationAnchors, "readAlpha") {
			codes = append(codes, change.Code)
		}
	}
	if !slices.Equal(codes, []string{"operation-description-changed", "response-property-enum-value-removed"}) {
		t.Fatalf("expected both changes for readAlpha, got %v", codes)
	}
}

func TestCompareMigratedContractRevisions(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := filepath.Join("..", "..", "..", "testdata", "contracts", version)
			base := capture(t, filepath.Join(dir, "v1", "contract.yaml"))
			revision := capture(t, filepath.Join(dir, "v2", "contract.yaml"))
			report := compare(t, base, revision)

			wantRemoved := []specdiff.RemovedOperation{
				{Anchor: "GET /summary", Method: "GET", Path: "/summary"},
				{Anchor: "listMembers", Method: "GET", Path: "/listing"},
				{Anchor: "readLegacy", Method: "GET", Path: "/legacy"},
			}
			var added []string
			for _, change := range report.Changes {
				if change.Code == "endpoint-added" {
					added = append(added, change.OperationAnchors...)
				}
			}
			if !slices.Equal(added, []string{"GET /overview", "checkHealth", "listMembers"}) ||
				!slices.Equal(report.RemovedOperations, wantRemoved) || report.BreakingCount != 7 {
				t.Fatalf("added = %v, removed = %+v, breaking = %d", added, report.RemovedOperations, report.BreakingCount)
			}
		})
	}
}

func TestCompareSamePathOperationIDAddition(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	writeFile(t, root, operationContract("description: List members"))
	base := capture(t, root)
	writeFile(t, root, operationContract("description: List members\n      operationId: listMembers"))
	report := compare(t, base, capture(t, root))

	if report.BreakingCount != 0 || len(report.RemovedOperations) != 0 || len(report.Changes) != 1 {
		t.Fatalf("Operation ID addition report = %+v", report)
	}
	change := report.Changes[0]
	if change.Code != "api-operation-id-added" || !slices.Equal(change.OperationAnchors, []string{"listMembers"}) ||
		change.RevisionLocation == nil || change.RevisionLocation.SpecFile != root {
		t.Fatalf("Operation ID addition = %+v", change)
	}
}

func TestCompareRejectsNonLocalReferences(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	base := contract.NewSourceBundle(root, map[string][]byte{root: []byte(operationContract("description: Before"))})
	for name, ref := range map[string]string{
		"HTTPS":       "https://me:private-token@example.invalid/shared.yaml#/Shared",
		"authority":   "//example.invalid/shared.yaml#/Shared",
		"file scheme": "file:./shared.yaml#/Shared",
		"URN":         "urn:shared",
		"query":       "shared.yaml?token=private-token#/Shared",
	} {
		t.Run(name, func(t *testing.T) {
			text := operationContract("description: After")
			text = strings.Replace(text, "{description: OK}", fmt.Sprintf("{$ref: %q}", ref), 1)
			revision := contract.NewSourceBundle(root, map[string][]byte{
				root: []byte(text),
				filepath.Join(filepath.Dir(root), "shared.yaml"): []byte("Shared: {description: OK}"),
			})
			_, err := (oasdiff.Differ{}).Compare(base, revision)
			if err == nil || !strings.Contains(err.Error(), "non-local Contract reference") ||
				strings.Contains(err.Error(), "private-token") {
				t.Fatalf("non-local reference error = %v", err)
			}
		})
	}
}

func TestCompareReportsStructuralContractChange(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	text := operationContract("description: List members")
	writeFile(t, root, strings.Replace(text, `version: "1"`, `version: "1", description: Before`, 1))
	base := capture(t, root)
	writeFile(t, root, strings.Replace(text, `version: "1"`, `version: "1", description: After`, 1))
	report := compare(t, base, capture(t, root))

	if report.BreakingCount != 0 || len(report.Changes) != 1 {
		t.Fatalf("Contract description change report = %+v", report)
	}
	change := report.Changes[0]
	if change.Code != "contract-description-changed" || len(change.OperationAnchors) != 0 ||
		change.BaseLocation == nil || change.RevisionLocation == nil ||
		change.BaseLocation.SpecFile != root || change.RevisionLocation.SpecFile != root ||
		change.BaseLocation.SpecLine != 2 || change.RevisionLocation.SpecLine != 2 {
		t.Fatalf("Contract description change = %+v", change)
	}
}

func TestCompareReportsAddedDraftOperation(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	writeFile(t, root, operationContract("description: List members"))
	base := capture(t, root)
	writeFile(t, root, operationContract("description: List members")+`  /draft:
    post:
      x-stability-level: draft
      responses:
        "200": {description: OK}
`)
	report := compare(t, base, capture(t, root))
	if report.BreakingCount != 0 || len(report.Changes) != 1 {
		t.Fatalf("draft Operation addition report = %+v", report)
	}
	change := report.Changes[0]
	if !slices.Equal(change.OperationAnchors, []string{"POST /draft"}) ||
		change.BaseLocation != nil || change.RevisionLocation == nil || change.RevisionLocation.SpecFile != root {
		t.Fatalf("draft Operation addition = %+v", change)
	}
}

func TestCompareUsesRevisionAnchorForOperationAddedToRenamedTemplate(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	text := `openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members/{id}:
    parameters:
      - name: id
        in: path
        required: true
        schema: {type: string}
    get:
      responses:
        "200": {description: OK}
`
	writeFile(t, root, text)
	base := capture(t, root)
	writeFile(t, root, strings.ReplaceAll(text, "id", "memberID")+`    post:
      responses:
        "200": {description: OK}
`)
	report := compare(t, base, capture(t, root))
	for _, change := range report.Changes {
		if change.Code == "endpoint-added" && slices.Equal(change.OperationAnchors, []string{"POST /members/{memberID}"}) {
			return
		}
	}
	t.Fatalf("added Operation has no revision anchor: %+v", report.Changes)
}

func TestCompareReportsContractTitleAlongsideAddedOperation(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	baseText := operationContract("description: List members")
	writeFile(t, root, baseText)
	base := capture(t, root)
	writeFile(t, root, strings.Replace(baseText, "title: Members", "title: Member Services", 1)+`  /new:
    get:
      responses:
        "200": {description: OK}
`)
	report := compare(t, base, capture(t, root))

	for _, change := range report.Changes {
		if change.Code == "contract-title-changed" {
			want := &specdiff.SourceLocation{SpecFile: root, SpecLine: 2, SpecColumn: 8}
			if len(change.OperationAnchors) != 0 || !reflect.DeepEqual(change.BaseLocation, want) ||
				!reflect.DeepEqual(change.RevisionLocation, want) {
				t.Fatalf("Contract title change = %+v", change)
			}
			return
		}
	}
	t.Fatalf("Contract title change missing: %+v", report.Changes)
}

func TestCompareReportsContractTagAlongsideOperationDescription(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	baseText := operationContract("description: Before") + "tags:\n  - name: members\n    description: Before\n"
	writeFile(t, root, baseText)
	base := capture(t, root)
	writeFile(t, root, strings.ReplaceAll(baseText, "Before", "After"))
	report := compare(t, base, capture(t, root))

	if len(report.Changes) != 2 || report.BreakingCount != 0 {
		t.Fatalf("Contract tag and Operation description changes = %+v", report)
	}
	tag, operation := report.Changes[0], report.Changes[1]
	want := &specdiff.SourceLocation{SpecFile: root, SpecLine: 12, SpecColumn: 5}
	if tag.Code != "contract-tag-description-changed" || len(tag.OperationAnchors) != 0 ||
		!reflect.DeepEqual(tag.BaseLocation, want) || !reflect.DeepEqual(tag.RevisionLocation, want) ||
		operation.Code != "operation-description-changed" || !slices.Equal(operation.OperationAnchors, []string{"GET /members"}) {
		t.Fatalf("Contract tag and Operation description changes = %+v", report.Changes)
	}
}

func TestCompareReportsRootExtensionAlongsideOperationDescription(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	baseText := operationContract("description: Before") + "x-ui-title: Before\n"
	writeFile(t, root, baseText)
	base := capture(t, root)
	writeFile(t, root, strings.ReplaceAll(baseText, "Before", "After"))
	report := compare(t, base, capture(t, root))

	if len(report.Changes) != 2 || report.BreakingCount != 0 {
		t.Fatalf("root extension and Operation description changes = %+v", report)
	}
	extension := report.Changes[0]
	want := &specdiff.SourceLocation{SpecFile: root, SpecLine: 10, SpecColumn: 1}
	if extension.Code != "contract-x-ui-title-changed" || len(extension.OperationAnchors) != 0 ||
		!reflect.DeepEqual(extension.BaseLocation, want) || !reflect.DeepEqual(extension.RevisionLocation, want) {
		t.Fatalf("root extension change = %+v", extension)
	}
}

func TestCompareReportsSharedSchemaMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, schemaType string
		breaking         int
	}{
		{name: "metadata only", schemaType: "string"},
		{name: "metadata and type", schemaType: "integer", breaking: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
			base := captureSharedSchema(t, "3.1.0", path,
				fmt.Sprintf(sharedSchema, `"description": "Before", "title": "Original", "type": "string"`))
			writeFile(t, path, "\n"+fmt.Sprintf(sharedSchema,
				fmt.Sprintf(`"description": "After", "title": "Renamed", "type": %q`, tc.schemaType)))
			report := compare(t, base, capture(t, base.Root()))

			for name, columns := range map[string][2]int{"description": {9, 9}, "title": {34, 33}} {
				var anchors []string
				for _, change := range report.Changes {
					if change.Code != "schema-"+name+"-changed" {
						continue
					}
					anchors = append(anchors, change.OperationAnchors...)
					wantBase := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: columns[0]}
					wantRevision := &specdiff.SourceLocation{SpecFile: path, SpecLine: 7, SpecColumn: columns[1]}
					if change.Breaking || !reflect.DeepEqual(change.BaseLocation, wantBase) ||
						!reflect.DeepEqual(change.RevisionLocation, wantRevision) {
						t.Errorf("schema %s change = %+v (%+v, %+v)", name, change, change.BaseLocation, change.RevisionLocation)
					}
				}
				if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) {
					t.Errorf("Operations with changed schema %s = %v, changes = %+v", name, anchors, report.Changes)
				}
			}
			if len(report.Changes) != 4+tc.breaking || report.BreakingCount != tc.breaking {
				t.Fatalf("report = %+v", report)
			}
		})
	}
}

func TestCompareResolvesCapturedSchemaResourceReferences(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "contract.yaml")
	schema := filepath.Join(dir, "schemas", "external.yaml")
	target := filepath.Join(dir, "schemas", "left", "target.yaml")
	control := filepath.Join(dir, "schemas", "right", "target.yaml")
	writeFile(t, root, `openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema: {$ref: schemas/external.yaml}
`)
	schemaText := `properties:
  left: {$id: left/external.yaml, properties: {member: {$ref: target.yaml}}, description: Before}
  right:
    $id: right/external.yaml
    properties:
      member: {$ref: target.yaml}
`
	writeFile(t, schema, schemaText)
	writeFile(t, target, "type: string")
	writeFile(t, control, "type: string")
	base := capture(t, root)

	writeFile(t, schema, strings.ReplaceAll(schemaText, "Before", "After"))
	writeFile(t, target, "\ntype: integer")
	revision := capture(t, root)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	report := compare(t, base, revision)

	var types, descriptions int
	for _, change := range report.Changes {
		switch change.Code {
		case "response-property-type-changed":
			types++
			if !slices.Equal(change.OperationAnchors, []string{"GET /members"}) ||
				change.BaseLocation == nil || change.BaseLocation.SpecFile != target ||
				change.RevisionLocation == nil || change.RevisionLocation.SpecFile != target ||
				change.BaseLocation.SpecLine != 1 || change.RevisionLocation.SpecLine != 2 {
				t.Errorf("changed reference target = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
		case "schema-description-changed":
			descriptions++
			want := &specdiff.SourceLocation{SpecFile: schema, SpecLine: 2, SpecColumn: 78}
			if !reflect.DeepEqual(change.BaseLocation, want) || !reflect.DeepEqual(change.RevisionLocation, want) {
				t.Errorf("changed description = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
		}
	}
	if types != 1 || descriptions != 1 {
		t.Fatalf("report = %+v", report)
	}
}

func TestCompareAttributesSharedParameterToInheritingOperations(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "contract.yaml")
	schema := filepath.Join(dir, "schema.yaml")
	writeFile(t, root, `openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members:
    parameters:
      - name: status
        in: query
        schema: {$ref: schema.yaml}
    get:
      operationId: listMembers
      responses:
        "200": {description: OK}
    post:
      responses:
        "200": {description: OK}
    delete:
      parameters:
        - name: status
          in: query
          schema: {type: string}
      responses:
        "200": {description: OK}
`)
	writeFile(t, schema, "type: string\ndescription: Before\nenum: [active, archived]")
	base := capture(t, root)
	writeFile(t, schema, "type: string\ndescription: After\nenum: [active]")
	report := compare(t, base, capture(t, root))

	anchors := make(map[string][]string)
	for _, change := range report.Changes {
		anchors[change.Code] = append(anchors[change.Code], change.OperationAnchors...)
		if change.BaseLocation == nil || change.RevisionLocation == nil ||
			change.BaseLocation.SpecFile != schema || change.RevisionLocation.SpecFile != schema {
			t.Errorf("inherited parameter change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
		}
	}
	want := []string{"POST /members", "listMembers"}
	if !slices.Equal(anchors["schema-description-changed"], want) ||
		!slices.Equal(anchors["request-parameter-enum-value-removed"], want) ||
		len(report.Changes) != 4 || report.BreakingCount != 2 {
		t.Fatalf("inherited parameter changes = %+v", report)
	}
}

func TestCompareReportsSharedResponseMetadataAlongsideTypeChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string"`))
	responsePath := filepath.Join(filepath.Dir(base.Root()), "responses.yaml")
	writeFile(t, responsePath, `Shared:

  description: Updated response
  x-description-display: true
  content:
    application/json:
      example: {value: 1}
      schema:
        $ref: ../parts/shared%20schema.json#/Shared
`)
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "integer"`))
	report := compare(t, base, capture(t, base.Root()))
	for code, locations := range map[string][2]*specdiff.SourceLocation{
		"response-description-changed": {
			{SpecFile: responsePath, SpecLine: 2, SpecColumn: 3},
			{SpecFile: responsePath, SpecLine: 3, SpecColumn: 3},
		},
		"response-x-description-display-changed": {nil, {SpecFile: responsePath, SpecLine: 4, SpecColumn: 3}},
		"media-type-example-changed":             {nil, {SpecFile: responsePath, SpecLine: 7, SpecColumn: 7}},
	} {
		var anchors []string
		for _, change := range report.Changes {
			if change.Code != code {
				continue
			}
			anchors = append(anchors, change.OperationAnchors...)
			if change.Breaking || !reflect.DeepEqual(change.BaseLocation, locations[0]) || !reflect.DeepEqual(change.RevisionLocation, locations[1]) {
				t.Errorf("response metadata change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
		}
		if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) {
			t.Errorf("affected Operations for %s = %v, report = %+v", code, anchors, report)
		}
	}
	if len(report.Changes) != 8 || report.BreakingCount != 2 {
		t.Fatalf("report = %+v", report)
	}
}

func TestCompareReportsSharedNamedMetadataAlongsideTypeChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string"`))
	responses := filepath.Join(filepath.Dir(base.Root()), "responses.yaml")
	const response = `Shared:
  description: OK
  content:
    application/json:
      examples:
        %s
      schema:
        $ref: ../parts/shared%%20schema.json#/Shared
  links:
    self: {operationId: readAlpha, description: %s}
`
	writeFile(t, responses, fmt.Sprintf(response, "removed: {value: old}\n        updated: {value: old}", "old"))
	base = capture(t, base.Root())
	writeFile(t, responses, fmt.Sprintf(response, "added: {value: 1}\n        updated: {value: 2}", "new"))
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "integer"`))
	report := compare(t, base, capture(t, base.Root()))
	want := map[string][2]*specdiff.SourceLocation{
		"response-links-changed": {
			{SpecFile: responses, SpecLine: 11, SpecColumn: 5},
			{SpecFile: responses, SpecLine: 11, SpecColumn: 5},
		},
		"media-type-examples-added":   {nil, {SpecFile: responses, SpecLine: 6, SpecColumn: 9}},
		"media-type-examples-removed": {{SpecFile: responses, SpecLine: 6, SpecColumn: 9}, nil},
		"media-type-examples-changed": {
			{SpecFile: responses, SpecLine: 7, SpecColumn: 9},
			{SpecFile: responses, SpecLine: 7, SpecColumn: 9},
		},
	}
	anchors := map[string][]string{}
	for _, change := range report.Changes {
		if pair, ok := want[change.Code]; ok {
			if change.Breaking || !reflect.DeepEqual(change.BaseLocation, pair[0]) || !reflect.DeepEqual(change.RevisionLocation, pair[1]) {
				t.Errorf("named metadata change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
			anchors[change.Code] = append(anchors[change.Code], change.OperationAnchors...)
		}
	}
	for code := range want {
		if !slices.Equal(anchors[code], []string{"GET /beta", "readAlpha"}) {
			t.Errorf("affected Operations for %s = %v", code, anchors[code])
		}
	}
	if len(report.Changes) != 10 || report.BreakingCount != 2 {
		t.Fatalf("report = %+v", report)
	}
}

func TestCompareReportsSharedHeaderDescriptionAlongsideTypeChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string"`))
	responses := filepath.Join(filepath.Dir(base.Root()), "responses.yaml")
	const response = `Shared:
  description: OK
  headers:
    X-Trace:
      $ref: header.yaml
  content:
    application/json:
      schema:
        $ref: ../parts/shared%20schema.json#/Shared
`
	writeFile(t, responses, response)
	header := filepath.Join(filepath.Dir(responses), "header.yaml")
	writeFile(t, header, "description: Before\nschema: {type: string}\n")
	base = capture(t, base.Root())
	writeFile(t, header, "\ndescription: After\nschema: {type: string}\n")
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "integer"`))
	report := compare(t, base, capture(t, base.Root()))
	var anchors []string
	for _, change := range report.Changes {
		if change.Code != "header-description-changed" {
			continue
		}
		anchors = append(anchors, change.OperationAnchors...)
		wantBase := &specdiff.SourceLocation{SpecFile: header, SpecLine: 1, SpecColumn: 1}
		wantRevision := &specdiff.SourceLocation{SpecFile: header, SpecLine: 2, SpecColumn: 1}
		if change.Breaking || !reflect.DeepEqual(change.BaseLocation, wantBase) || !reflect.DeepEqual(change.RevisionLocation, wantRevision) {
			t.Errorf("header description change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
		}
	}
	if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) || len(report.Changes) != 4 || report.BreakingCount != 2 {
		t.Fatalf("affected Operations = %v, report = %+v", anchors, report)
	}
}

func TestCompareReportsTypedEnumValueLocations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"enum": [1, "1", {"name":"keep"}, true, "true"]`))
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"enum": [1, {"name":"keep"}, true]`))

	report := compare(t, base, capture(t, base.Root()))
	columns := map[string][]int{}
	for _, change := range report.Changes {
		if change.Code != "response-property-enum-value-removed" || len(change.OperationAnchors) != 1 {
			t.Fatalf("unexpected enum change = %+v", change)
		}
		wantRevision := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 9}
		if change.BaseLocation == nil || change.BaseLocation.SpecFile != path || change.BaseLocation.SpecLine != 6 ||
			!reflect.DeepEqual(change.RevisionLocation, wantRevision) || change.Breaking {
			t.Fatalf("enum change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
		}
		anchor := change.OperationAnchors[0]
		columns[anchor] = append(columns[anchor], change.BaseLocation.SpecColumn)
	}
	if want := (map[string][]int{"GET /beta": {21, 49}, "readAlpha": {21, 49}}); !reflect.DeepEqual(columns, want) || report.BreakingCount != 0 {
		t.Fatalf("enum locations by Operation = %v, breaking count = %d", columns, report.BreakingCount)
	}
}

func TestCompareReportsCompoundEnumMembersOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	const full = `"enum": [{"foo":1}, {"foo":2}, null, "null", [1]]`
	const narrow = `"enum": [{"foo":2}]`
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, full))
	writeFile(t, path, fmt.Sprintf(sharedSchema, narrow))
	revision := capture(t, base.Root())

	for _, tc := range []struct {
		action         string
		base, revision contract.SourceBundle
		breaking       int
	}{
		{"removed", base, revision, 0},
		{"added", revision, base, 8},
	} {
		t.Run(tc.action, func(t *testing.T) {
			report := compare(t, tc.base, tc.revision)
			columns := map[string][]int{}
			for _, change := range report.Changes {
				if change.Code != "response-property-enum-value-"+tc.action || len(change.OperationAnchors) != 1 {
					t.Fatalf("unexpected enum change = %+v", change)
				}
				member, field := change.BaseLocation, change.RevisionLocation
				if tc.action == "added" {
					member, field = field, member
				}
				wantField := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 9}
				if member == nil || member.SpecFile != path || member.SpecLine != 6 || !reflect.DeepEqual(field, wantField) {
					t.Fatalf("enum locations = %+v / %+v, change = %+v", member, field, change)
				}
				anchor := change.OperationAnchors[0]
				columns[anchor] = append(columns[anchor], member.SpecColumn)
			}
			for _, c := range columns {
				slices.Sort(c)
			}
			want := map[string][]int{"GET /beta": {18, 40, 46, 54}, "readAlpha": {18, 40, 46, 54}}
			if !reflect.DeepEqual(columns, want) || report.BreakingCount != tc.breaking {
				t.Fatalf("enum locations by Operation = %v, breaking count = %d", columns, report.BreakingCount)
			}
		})
	}
}

func TestCompareReportsSharedSchemaExtensionAlongsideTypeChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string", "x-ui-label": "Original"`))
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "integer", "x-ui-label": "Edited"`))
	report := compare(t, base, capture(t, base.Root()))
	var anchors []string
	for _, change := range report.Changes {
		if change.Code != "schema-x-ui-label-changed" {
			continue
		}
		anchors = append(anchors, change.OperationAnchors...)
		wantBase := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 27}
		wantRevision := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 28}
		if change.Breaking || !reflect.DeepEqual(change.BaseLocation, wantBase) || !reflect.DeepEqual(change.RevisionLocation, wantRevision) {
			t.Errorf("schema extension change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
		}
	}
	if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) || len(report.Changes) != 4 || report.BreakingCount != 2 {
		t.Fatalf("affected Operations = %v, report = %+v", anchors, report)
	}
}

func TestCompareReportsSharedSchemaDefinitionAddedAlongsideTypeChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type": "string"`))
	writeFile(t, path, fmt.Sprintf(sharedSchema, `"type": "integer", "$defs": {"choice": {"type": "string"}}`))
	report := compare(t, base, capture(t, base.Root()))
	var anchors []string
	for _, change := range report.Changes {
		if change.Code != "schema-$defs-added" {
			continue
		}
		anchors = append(anchors, change.OperationAnchors...)
		wantRevision := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 38}
		if change.Breaking || change.BaseLocation != nil || !reflect.DeepEqual(change.RevisionLocation, wantRevision) || !strings.Contains(change.Summary, "choice") {
			t.Errorf("schema definition change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
		}
	}
	if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) || len(report.Changes) != 4 || report.BreakingCount != 2 {
		t.Fatalf("affected Operations = %v, report = %+v", anchors, report)
	}
}

func TestCompareUsesCapturedDriveAbsoluteReferences(t *testing.T) {
	for _, tc := range []struct{ root, shared, reference string }{
		{"C:/dir/contract.yaml", "C:/dir/parts/shared.yaml", "c:/dir/parts/shared.yaml"},
		{"C:/dir/contract.yaml", "C:/dir/parts/shared.yaml", "C%3A/dir/parts/shared.yaml"},
		{"C:/dir/contract.yaml", "D:/shared/shared.yaml", "d:/shared/shared.yaml"},
		{"c:/dir/contract.yaml", "c:/dir/parts/shared.yaml", "C%3A/dir/parts/shared.yaml"},
	} {
		t.Run(tc.root+" "+tc.reference, func(t *testing.T) {
			root := filepath.FromSlash(tc.root)
			shared := filepath.FromSlash(tc.shared)
			leaf := filepath.Join(filepath.Dir(shared), "leaf.yaml")
			text := fmt.Sprintf(`openapi: 3.1.0
info: {title: Captured, version: "1"}
paths:
  /items:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema: {$ref: %q}
`, tc.reference)
			files := map[string][]byte{
				root:   []byte(text),
				shared: []byte("type: object\nproperties:\n  value: {$ref: leaf.yaml}\n"),
				leaf:   []byte("type: string\n"),
			}
			base := contract.NewSourceBundle(root, files)
			files[leaf] = []byte("\ntype: integer\n")
			revision := contract.NewSourceBundle(root, files)
			report := compare(t, base, revision)
			if len(report.Changes) != 1 || report.BreakingCount != 1 {
				t.Fatalf("report = %+v", report)
			}
			change := report.Changes[0]
			wantBase := &specdiff.SourceLocation{SpecFile: leaf, SpecLine: 1, SpecColumn: 1}
			wantRevision := &specdiff.SourceLocation{SpecFile: leaf, SpecLine: 2, SpecColumn: 1}
			if change.Code != "response-property-type-changed" || !slices.Equal(change.OperationAnchors, []string{"GET /items"}) ||
				!reflect.DeepEqual(change.BaseLocation, wantBase) || !reflect.DeepEqual(change.RevisionLocation, wantRevision) {
				t.Fatalf("drive reference change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
		})
	}
}

func TestCompareReportsPathItemMetadataAlongsideOperationDescription(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	baseText := strings.Replace(operationContract("description: Before"), "    # public Operation",
		"    summary: Before\n    description: Before", 1) + `    post:
      operationId: publishMember
      responses:
        "200": {description: OK}
`
	writeFile(t, root, baseText)
	base := capture(t, root)
	writeFile(t, root, strings.ReplaceAll(baseText, "Before", "After"))
	report := compare(t, base, capture(t, root))

	want := map[string]int{"path-summary-changed": 5, "path-description-changed": 6}
	for _, change := range report.Changes {
		if line, ok := want[change.Code]; ok {
			location := &specdiff.SourceLocation{SpecFile: root, SpecLine: line, SpecColumn: 5}
			if !slices.Equal(change.OperationAnchors, []string{"GET /members", "publishMember"}) ||
				!reflect.DeepEqual(change.BaseLocation, location) || !reflect.DeepEqual(change.RevisionLocation, location) {
				t.Errorf("Path Item metadata change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
			delete(want, change.Code)
		}
	}
	if len(want) != 0 || len(report.Changes) != 3 || report.BreakingCount != 0 {
		t.Fatalf("missing %v, report = %+v", want, report)
	}
}

func TestCompareReportsUnusedComponentsAlongsideOperationChanges(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	baseText := `openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members:
    get:
      description: Before
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  first: {$ref: '#/components/schemas/Used'}
                  second: {$ref: '#/components/schemas/Used'}
components:
  schemas:
    Used:
      type: string
      description: Before
    Unused:
      type: string
      description: Before
  examples:
    UnusedExample: {value: Before}
`
	writeFile(t, root, baseText)
	base := capture(t, root)
	writeFile(t, root, strings.ReplaceAll(baseText, "Before", "After"))
	report := compare(t, base, capture(t, root))

	want := map[string]struct {
		line, column int
		anchors      []string
	}{
		"contract-component-examples-changed": {26, 5, nil},
		"schema-description-changed":          {24, 7, nil},
		"operation-description-changed":       {6, 7, []string{"GET /members"}},
	}
	usedSchemaChanges := 0
	for _, change := range report.Changes {
		if change.Code == "schema-description-changed" && len(change.OperationAnchors) != 0 {
			if !slices.Equal(change.OperationAnchors, []string{"GET /members"}) {
				t.Errorf("used component change = %+v", change)
			}
			usedSchemaChanges++
			continue
		}
		if changeWant, ok := want[change.Code]; ok {
			location := &specdiff.SourceLocation{SpecFile: root, SpecLine: changeWant.line, SpecColumn: changeWant.column}
			if !slices.Equal(change.OperationAnchors, changeWant.anchors) ||
				!reflect.DeepEqual(change.BaseLocation, location) || !reflect.DeepEqual(change.RevisionLocation, location) {
				t.Errorf("change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
			delete(want, change.Code)
		}
	}
	if len(want) != 0 || usedSchemaChanges != 1 || len(report.Changes) != 4 || report.BreakingCount != 0 {
		t.Fatalf("missing %v, report = %+v", want, report)
	}
}

func TestCompareLocatesSharedBooleanSchemaChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts", "shared schema.json")
	base := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type":"object","properties":{"flag": true}`))
	revision := captureSharedSchema(t, "3.1.0", path, fmt.Sprintf(sharedSchema, `"type":"object","properties":{"flag": false}`))
	report := compare(t, base, revision)

	location := &specdiff.SourceLocation{SpecFile: path, SpecLine: 6, SpecColumn: 47}
	var anchors []string
	for _, change := range report.Changes {
		if change.Code != "response-property-schema-became-false" {
			continue
		}
		anchors = append(anchors, change.OperationAnchors...)
		if !reflect.DeepEqual(change.BaseLocation, location) || !reflect.DeepEqual(change.RevisionLocation, location) {
			t.Errorf("Boolean schema change = %+v (%+v, %+v), want both locations %+v", change, change.BaseLocation, change.RevisionLocation, location)
		}
	}
	if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) {
		t.Fatalf("Boolean schema changes attributed to %v, report = %+v", anchors, report)
	}
}

func TestCompareLocatesWholeFileBooleanSchemaChanges(t *testing.T) {
	for _, tc := range []struct{ name, before string }{
		{"boolean", "\n  true\n"},
		{"mapping", "\n  description: Before\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root := filepath.Join(dir, "contract.yaml")
			parts := filepath.Join(dir, "parts.yaml")
			writeFile(t, root, fmt.Sprintf(sharedSchemaContract, "3.1.0"))
			writeFile(t, filepath.Join(dir, "responses.yaml"), `Shared:
  description: OK
  content:
    application/json:
      schema: {$ref: parts.yaml}
`)
			writeFile(t, parts, tc.before)
			base := capture(t, root)
			writeFile(t, parts, "\n\n  false\n")
			revision := capture(t, root)
			writeFile(t, parts, "{}\n")
			report := compare(t, base, revision)

			wantBase := &specdiff.SourceLocation{SpecFile: parts, SpecLine: 2, SpecColumn: 3}
			wantRevision := &specdiff.SourceLocation{SpecFile: parts, SpecLine: 3, SpecColumn: 3}
			var anchors []string
			for _, change := range report.Changes {
				if change.Code != "response-body-schema-became-false" {
					continue
				}
				anchors = append(anchors, change.OperationAnchors...)
				if !change.Breaking || !reflect.DeepEqual(change.BaseLocation, wantBase) || !reflect.DeepEqual(change.RevisionLocation, wantRevision) {
					t.Errorf("Boolean schema change = %+v (%+v, %+v), want locations %+v and %+v", change, change.BaseLocation, change.RevisionLocation, wantBase, wantRevision)
				}
			}
			if !slices.Equal(anchors, []string{"GET /beta", "readAlpha"}) || report.BreakingCount != 2 {
				t.Fatalf("Boolean schema changes attributed to %v, report = %+v", anchors, report)
			}
		})
	}
}

func TestCompareReportsInheritedParameterSubschemaAlongsideOperationDescriptions(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "contract.yaml")
	schema := filepath.Join(dir, "schema.yaml")
	const before = `openapi: 3.1.0
info: {title: Members, version: "1"}
paths:
  /members:
    parameters:
      - name: status
        in: query
        schema: {$ref: schema.yaml}
    get:
      operationId: listMembers
      description: Before
      responses:
        "200": {description: OK}
    post:
      description: Before
      responses:
        "200": {description: OK}
`
	writeFile(t, root, before)
	writeFile(t, schema, "allOf:\n  - type: string\n")
	base := capture(t, root)
	writeFile(t, root, strings.ReplaceAll(before, "Before", "After"))
	writeFile(t, schema, "allOf:\n  - type: string\n  - minLength: 5\n")
	revision := capture(t, root)

	location := &specdiff.SourceLocation{SpecFile: schema, SpecLine: 3, SpecColumn: 5}
	for _, test := range []struct {
		name                           string
		base, revision                 contract.SourceBundle
		baseLocation, revisionLocation *specdiff.SourceLocation
	}{
		{name: "added", base: base, revision: revision, revisionLocation: location},
		{name: "removed", base: revision, revision: base, baseLocation: location},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := compare(t, test.base, test.revision)
			var anchors []string
			for _, change := range report.Changes {
				if change.Code != "schema-allOf-"+test.name {
					continue
				}
				anchors = append(anchors, change.OperationAnchors...)
				if !reflect.DeepEqual(change.BaseLocation, test.baseLocation) || !reflect.DeepEqual(change.RevisionLocation, test.revisionLocation) {
					t.Errorf("Subschema change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
				}
			}
			if !slices.Equal(anchors, []string{"POST /members", "listMembers"}) || len(report.Changes) != 4 {
				t.Fatalf("Subschema changes attributed to %v, report = %+v", anchors, report)
			}
		})
	}
}

func TestCompareReportsPathItemWithoutOperations(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contract.yaml")
	writeFile(t, root, operationContract("description: Before"))
	base := capture(t, root)
	writeFile(t, root, operationContract("description: After")+"  /hidden: {summary: Hidden path}\n")
	revision := capture(t, root)

	location := &specdiff.SourceLocation{SpecFile: root, SpecLine: 10, SpecColumn: 3}
	for _, test := range []struct {
		name                           string
		base, revision                 contract.SourceBundle
		baseLocation, revisionLocation *specdiff.SourceLocation
	}{
		{name: "added", base: base, revision: revision, revisionLocation: location},
		{name: "removed", base: revision, revision: base, baseLocation: location},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := compare(t, test.base, test.revision)
			if len(report.Changes) != 2 || len(report.RemovedOperations) != 0 || report.BreakingCount != 0 {
				t.Fatalf("Path Item report = %+v", report)
			}
			change := report.Changes[0]
			if change.Code != "path-"+test.name || len(change.OperationAnchors) != 0 ||
				!reflect.DeepEqual(change.BaseLocation, test.baseLocation) || !reflect.DeepEqual(change.RevisionLocation, test.revisionLocation) {
				t.Fatalf("Path Item change = %+v (%+v, %+v)", change, change.BaseLocation, change.RevisionLocation)
			}
		})
	}
}
