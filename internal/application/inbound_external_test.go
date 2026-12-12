package application_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
)

func TestInboundExternalConditionalSchemaInEscapedPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "contracts#100% draft")
	writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n")
	for name, data := range map[string]string{
		"contract.yaml": `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                nested:
                  properties:
                    "a/b~c": {maxLength: 25}
              if:
                required: [enabled]
              then: {$ref: 'branch%231%25.yaml'}
      responses: {'200': {description: OK}}
`,
		"branch#1%.yaml": `type: object
properties:
  nested:
    properties:
      "a/b~c": {type: integer}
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
		name string
		body string
		bad  bool
	}{
		{"active branch accepts integer", `{"enabled":true,"nested":{"a/b~c":3}}`, false},
		{"inactive branch accepts string", `{"nested":{"a/b~c":"allowed"}}`, false},
		{"active branch rejects string", `{"enabled":true,"nested":{"a/b~c":"bad"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			result := service.ValidateRequest(req, "")
			if !tc.bad {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("valid request rejected: %+v", result.Violations)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("unexpected result: %+v", result)
			}
			got := result.Violations[0]
			if got.Pointer == nil || *got.Pointer != "/nested/a~1b~0c" ||
				got.SpecFile != "branch#1%.yaml" || got.SpecLine != 5 || got.SpecColumn != 23 {
				t.Errorf("violation = %+v, want /nested/a~1b~0c at branch#1%%.yaml:5:23", got)
			}
		})
	}
}
