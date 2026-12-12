package application_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/validation"
)

func TestInboundParameterExternalArrayItemCoordinates(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			root := t.TempDir()
			writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n")
			for name, data := range map[string]string{
				"contract.yaml": fmt.Sprintf(`openapi: %s
info: {title: Tags, version: '1'}
paths:
  /items:
    get:
      parameters:
        - name: tags
          in: query
          schema: {type: array, maxItems: 1, items: {$ref: 'tag.yaml'}}
      responses: {'200': {description: OK}}
  /items/{tags}:
    get:
      parameters:
        - name: tags
          in: path
          required: true
          schema: {type: array, maxItems: 1, items: {$ref: 'tag.yaml'}}
      responses: {'200': {description: OK}}
  /shared-items:
    get:
      parameters:
        - $ref: 'parameters.yaml#/QueryTags'
      responses: {'200': {description: OK}}
  /shared-items/{tags}:
    get:
      parameters:
        - $ref: 'parameters.yaml#/PathTags'
      responses: {'200': {description: OK}}
`, version),
				"tag.yaml": "type: string\nenum: [published]\n",
				"parameters.yaml": `QueryTags:
  name: tags
  in: query
  schema: {type: array, items: {$ref: '#/Tag'}}
PathTags:
  name: tags
  in: path
  required: true
  schema: {type: array, items: {$ref: '#/Tag'}}
Tag:
  type: string
  enum: [published]
`,
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			service, err := application.LoadService(root, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(service.Close)

			for _, tc := range []struct {
				name, location, target, invalid, file string
				line, column                          int
			}{
				{"query", "query", "/items?tags=", "draft-private-value", "tag.yaml", 2, 7},
				{"path", "path", "/items/", "draft-private-value", "tag.yaml", 2, 7},
				{"query with only local failure", "query", "/items?tags=", "published&tags=published", "contract.yaml", 9, 43},
				{"query with local failure", "query", "/items?tags=", "draft-private-value&tags=draft-private-value", "tag.yaml", 2, 7},
				{"path with local failure", "path", "/items/", "draft-private-value,draft-private-value", "tag.yaml", 2, 7},
				{"shared query", "query", "/shared-items?tags=", "draft-private-value", "parameters.yaml", 12, 9},
				{"shared path", "path", "/shared-items/", "draft-private-value", "parameters.yaml", 12, 9},
			} {
				t.Run(tc.name, func(t *testing.T) {
					good := service.ValidateRequest(httptest.NewRequest(http.MethodGet, tc.target+"published", nil), "")
					if good.Problem != nil || len(good.Violations) != 0 {
						t.Fatalf("valid tags rejected: %+v", good)
					}
					bad := service.ValidateRequest(httptest.NewRequest(http.MethodGet, tc.target+tc.invalid, nil), "")
					if bad.Problem == nil || bad.Problem.Status != http.StatusBadRequest || len(bad.Violations) != 1 {
						t.Fatalf("expected a single parameter Contract Violation, got %+v", bad)
					}
					finding := bad.Violations[0]
					if finding.Kind != validation.ParameterViolation || finding.ParameterName != "tags" || finding.ParameterLocation != tc.location ||
						finding.Pointer != nil || finding.SpecFile != tc.file || finding.SpecLine != tc.line || finding.SpecColumn != tc.column {
						t.Errorf("expected tags diagnostic at %s:%d:%d, got %+v", tc.file, tc.line, tc.column, finding)
					}
					encoded, err := json.Marshal(bad.Problem)
					if err != nil || strings.Contains(string(encoded), "draft-private-value") {
						t.Errorf("unsafe Problem Details: %s (%v)", encoded, err)
					}
				})
			}
		})
	}
}

func TestInboundEmptyHeaderParameter(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Header values, version: '1'}
paths:
  /optional:
    get:
      parameters:
        - name: X-Label
          in: header
          schema: {type: string, minLength: 1}
      responses: {'200': {description: OK}}
  /required:
    get:
      parameters:
        - name: X-Label
          in: header
          required: true
          schema: {type: string, maxLength: 0}
      responses: {'200': {description: OK}}
`)
	for _, tc := range []struct {
		name, path string
		present    bool
		invalid    bool
	}{
		{"absent optional header", "/optional", false, false},
		{"empty optional header must meet its schema", "/optional", true, true},
		{"absent required header", "/required", false, true},
		{"present empty header meets its schema", "/required", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.present {
				request.Header.Set("x-label", "")
			}
			result := service.ValidateRequest(request, "")
			if !tc.invalid {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("valid request rejected: %+v", result.Violations)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("expected a single header Contract Violation, got %+v", result)
			}
			finding := result.Violations[0]
			if finding.Kind != validation.ParameterViolation || finding.ParameterName != "X-Label" ||
				finding.ParameterLocation != "header" || finding.Pointer != nil || finding.SpecFile != "contract.yaml" {
				t.Errorf("unexpected header diagnostic: %+v", finding)
			}
		})
	}
}

func TestInboundNamedScalarParameterExternalConstraint(t *testing.T) {
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n")
	for name, data := range map[string]string{
		"contract.yaml": `openapi: 3.1.0
info: {title: Parameter locations, version: '1'}
paths:
  /composed:
    get:
      parameters:
        - name: label
          in: query
          schema:
            type: string
            allOf:
              - $ref: 'parameters.yaml#/Postal'
      responses: {'200': {description: OK}}
  /alternative:
    get:
      parameters:
        - name: label
          in: query
          schema:
            oneOf:
              - {type: integer, minimum: 100}
              - $ref: 'parameters.yaml#/Postal'
      responses: {'200': {description: OK}}
`,
		"parameters.yaml": "Postal:\n  type: string\n  pattern: '^[0-9]{5}$'\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	service, err := application.LoadService(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)

	for _, target := range []string{"/composed?label=private-value", "/alternative?label=private-value"} {
		result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, target, nil), "")
		if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
			t.Fatalf("expected a single query Contract Violation, got %+v", result)
		}
		finding := result.Violations[0]
		if finding.Kind != validation.ParameterViolation || finding.ParameterName != "label" || finding.ParameterLocation != "query" ||
			finding.Pointer != nil || finding.SpecFile != "parameters.yaml" || finding.SpecLine != 3 || finding.SpecColumn != 3 {
			t.Errorf("expected label diagnostic at parameters.yaml:3:3, got %+v", finding)
		}
		encoded, err := json.Marshal(result.Problem)
		if err != nil || strings.Contains(string(encoded), "private-value") {
			t.Errorf("unsafe Problem Details: %s (%v)", encoded, err)
		}
	}
}
