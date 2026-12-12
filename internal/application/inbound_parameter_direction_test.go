package application_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/validation"
)

func TestInboundReadOnlyContentParameter(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			root := t.TempDir()
			writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n")
			for name, data := range map[string]string{
				"contract.yaml": fmt.Sprintf(`openapi: %s
info: {title: Directional parameters, version: '1'}
paths:
  /check:
    get:
      parameters:
        - name: filter
          in: query
          required: true
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Filter'}
        - name: X-Filter
          in: header
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Filter'}
        - name: filter
          in: cookie
          content:
            application/yaml:
              schema: {$ref: '#/components/schemas/Filter'}
      responses: {'200': {description: OK}}
  /check/{filter}:
    parameters:
      - name: filter
        in: path
        required: true
        content:
          application/json:
            schema:
              type: object
              oneOf:
                - required: [full, identifier]
                  properties:
                    full: {type: boolean}
                    identifier: {type: string, readOnly: true}
                - required: [brief]
                  properties:
                    brief: {type: boolean}
                    identifier: {type: string}
    get:
      responses: {'200': {description: OK}}
components:
  schemas:
    Filter:
      type: object
      properties:
        term: {type: string}
        identifier: {$ref: 'identifier.yaml'}
`, version),
				"identifier.yaml": "type: string\nreadOnly: true\n",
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
				name, location, value string
				violations            int
				readOnlyFile          string
				readOnlyLine          int
			}{
				{name: "schema permits extra query fields", location: "query", value: `{"term":"all","extra":true}`},
				{name: "query readOnly", location: "query", value: `{"term":"all","identifier":"private-value","private-key":true}`, violations: 1, readOnlyFile: "identifier.yaml", readOnlyLine: 2},
				{name: "query readOnly beside invalid field", location: "query", value: `{"term":5,"identifier":"private-value"}`, violations: 2, readOnlyFile: "identifier.yaml", readOnlyLine: 2},
				{name: "malformed query content", location: "query", value: `{"identifier":"private-value"`, violations: 1},
				{name: "header writable fields", location: "header", value: `{"term":"all"}`},
				{name: "header readOnly", location: "header", value: `{"identifier":"private-value"}`, violations: 1, readOnlyFile: "identifier.yaml", readOnlyLine: 2},
				{name: "cookie writable fields", location: "cookie", value: `{term: all}`},
				{name: "cookie readOnly", location: "cookie", value: `{identifier: private-value}`, violations: 1, readOnlyFile: "identifier.yaml", readOnlyLine: 2},
				{name: "path omits required readOnly field", location: "path", value: `{"full":true}`},
				{name: "path ignores inactive branch", location: "path", value: `{"brief":true,"identifier":"allowed"}`},
				{name: "path readOnly in selected branch", location: "path", value: `{"full":true,"identifier":"private-value"}`, violations: 1, readOnlyFile: "contract.yaml", readOnlyLine: 37},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					parameter := "filter"
					request := httptest.NewRequest(http.MethodGet, "/check?filter=%7B%7D", nil)
					switch tc.location {
					case "query":
						request.URL.RawQuery = "filter=" + url.QueryEscape(tc.value)
					case "header":
						parameter = "X-Filter"
						request.Header.Set(parameter, tc.value)
					case "cookie":
						request.AddCookie(&http.Cookie{Name: parameter, Value: tc.value})
					case "path":
						request = httptest.NewRequest(http.MethodGet, "/check/"+url.PathEscape(tc.value), nil)
					}
					result := service.ValidateRequest(request, "")
					if tc.violations == 0 {
						if result.Problem != nil || len(result.Violations) != 0 {
							t.Fatalf("valid filter rejected: %+v", result)
						}
						return
					}
					if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != tc.violations {
						t.Fatalf("expected %d parameter Contract Violations, got %+v", tc.violations, result)
					}
					var readOnlyFound bool
					for _, item := range result.Violations {
						if item.Kind != validation.ParameterViolation || item.Direction != validation.InboundDirection ||
							item.ParameterName != parameter || item.ParameterLocation != tc.location || item.Pointer != nil {
							t.Errorf("expected a %s %s diagnostic, got %+v", tc.location, parameter, item)
						}
						if strings.Contains(item.Reason, "read-only") {
							readOnlyFound = true
							if item.SpecFile != tc.readOnlyFile || item.SpecLine != tc.readOnlyLine || item.SpecColumn < 1 {
								t.Errorf("expected a readOnly diagnostic at %s:%d, got %+v", tc.readOnlyFile, tc.readOnlyLine, item)
							}
						}
					}
					if readOnlyFound != (tc.readOnlyFile != "") {
						t.Errorf("unexpected readOnly enforcement: %+v", result.Violations)
					}
					report, err := json.Marshal(result.Problem)
					if err != nil || strings.Contains(string(report), "private-value") || strings.Contains(string(report), "private-key") {
						t.Errorf("unsafe Problem Details: %s (%v)", report, err)
					}
				})
			}
		})
	}
}
