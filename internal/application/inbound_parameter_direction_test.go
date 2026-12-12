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

func TestInboundReadOnlySchemaParameter(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for _, tc := range []struct {
			name, location, style, explode, writable, readOnly string
		}{
			{"exploded query", "query", "form", "true", "term=all", "term=all&identifier=private-value"},
			{"packed query", "query", "form", "false", "filter=term,all", "filter=term,all,identifier,private-value"},
			{"deep query", "query", "deepObject", "true", "filter[term]=all", "filter[term]=all&filter[identifier]=private-value"},
			{"simple path", "path", "simple", "false", "term,all", "term,all,identifier,private-value"},
			{"exploded path", "path", "simple", "true", "term=all", "term=all,identifier=private-value"},
			{"simple header", "header", "simple", "false", "term,all", "term,all,identifier,private-value"},
			{"exploded header", "header", "simple", "true", "term=all", "term=all,identifier=private-value"},
			{"packed cookie", "cookie", "form", "false", "filter=term,all", "filter=term,all,identifier,private-value"},
			{"exploded cookie", "cookie", "form", "true", "term=all", "term=all; identifier=private-value"},
			{"default cookie accepts packed", "cookie", "form", "", "filter=term,all", "filter=term,all,identifier,private-value"},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				route, name := "/check", "filter"
				if tc.location == "path" {
					route += "/{filter}"
				}
				if tc.location == "header" {
					name = "X-Filter"
				}
				var explode string
				if tc.explode != "" {
					explode = "explode: " + tc.explode
				}
				service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Directional parameters, version: '1'}
paths:
  '%s':
    get:
      parameters:
        - name: %s
          in: %s
          required: true
          style: %s
          %s
          schema: {$ref: '#/components/schemas/Filter'}
      responses: {'200': {description: OK}}
components:
  schemas:
    Filter:
      type: object
      properties:
        term: {type: string}
        identifier: {type: string, readOnly: true}
      required: [term, identifier]
`, version, route, name, tc.location, tc.style, explode))

				check := func(value string) validation.InboundResult {
					request := httptest.NewRequest(http.MethodGet, "/check", nil)
					switch tc.location {
					case "query":
						request.URL.RawQuery = value
					case "path":
						request = httptest.NewRequest(http.MethodGet, "/check/"+value, nil)
					case "header":
						request.Header.Set(name, value)
					case "cookie":
						request.Header.Set("Cookie", value)
					}
					return service.ValidateRequest(request, "")
				}
				if result := check(tc.writable); result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("writable fields should pass without required readOnly fields: %+v", result)
				}
				result := check(tc.readOnly)
				if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
					t.Fatalf("expected one readOnly Contract Violation, got %+v", result)
				}
				item := result.Violations[0]
				if item.Kind != validation.ParameterViolation || item.Direction != validation.InboundDirection ||
					item.ParameterName != name || item.ParameterLocation != tc.location || item.Pointer != nil ||
					!strings.Contains(item.Reason, "read-only") || item.SpecFile != "contract.yaml" ||
					item.SpecLine != 20 || item.SpecColumn < 1 {
					t.Errorf("expected a readOnly diagnostic for %s %s at contract.yaml:20, got %+v", tc.location, name, item)
				}
				problem, err := json.Marshal(result.Problem)
				if err != nil || strings.Contains(string(problem), "private-value") {
					t.Errorf("unsafe Problem Details: %s (%v)", problem, err)
				}
			})
		}
	}
}

func TestInboundDeepObjectReadOnly(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for _, schema := range []struct{ name, body string }{
			{"inferred object", `properties:
  code: {type: string, pattern: '^[0-9]{4}$'}
  identifier: {type: string, readOnly: true}
required: [code, identifier]`},
			{"composed object", `type: object
allOf:
  - properties:
      code: {type: string, pattern: '^[0-9]{4}$'}
      identifier: {type: string, readOnly: true}
    required: [code, identifier]`},
		} {
			t.Run(version+"/"+schema.name, func(t *testing.T) {
				service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Deep query parameters, version: '1'}
paths:
  /check:
    get:
      parameters:
        - name: filter
          in: query
          style: deepObject
          explode: true
          required: true
          schema:
            %s
      responses: {'200': {description: OK}}
`, version, strings.ReplaceAll(schema.body, "\n", "\n            ")))
				for _, tc := range []struct {
					name, query string
					status      int
					readOnly    bool
				}{
					{name: "missing required filter", status: http.StatusBadRequest},
					{name: "writable code omits required readOnly property", query: "filter%5Bcode%5D=0005"},
					{name: "readOnly property", query: "filter%5Bcode%5D=0005&filter%5Bidentifier%5D=private-value", status: http.StatusBadRequest, readOnly: true},
				} {
					t.Run(tc.name, func(t *testing.T) {
						request := httptest.NewRequest(http.MethodGet, "/check?"+tc.query, nil)
						result := service.ValidateRequest(request, "")
						if tc.status == 0 {
							if result.Problem != nil || len(result.Violations) != 0 {
								t.Fatalf("valid query rejected: %+v", result)
							}
							return
						}
						if result.Problem == nil || result.Problem.Status != tc.status || len(result.Violations) != 1 {
							t.Fatalf("expected one parameter Contract Violation, got %+v", result)
						}
						item := result.Violations[0]
						if item.Kind != validation.ParameterViolation || item.ParameterName != "filter" || item.ParameterLocation != "query" ||
							strings.Contains(item.Reason, "read-only") != tc.readOnly {
							t.Errorf("unexpected parameter diagnostic: %+v", item)
						}
					})
				}
			})
		}
	}
}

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
