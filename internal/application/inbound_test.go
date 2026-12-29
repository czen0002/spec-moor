package application_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/validation"
)

func TestInboundOperationMatch(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Members, version: '1'}
servers: [{url: 'https://example.test/items'}]
paths:
  /items/{item}:
    put:
      operationId: updateItem
      parameters:
        - name: item
          in: path
          required: true
          schema: {type: string, enum: ['%2F', 'a/b']}
      responses: {'200': {description: OK}}
  /items/member-{item}:
    put:
      operationId: updateMemberItem
      parameters:
        - name: item
          in: path
          required: true
          schema: {type: string, enum: ['ok']}
      responses: {'200': {description: OK}}
  /items/unavailable: {}
  /items/current:
    get:
      operationId: currentItem
      responses: {'200': {description: OK}}
    delete:
      responses: {'204': {description: Deleted}}
`)
	for _, tt := range []struct {
		name, method, path, operation, value string
		status                               int
		allow                                []string
		mode                                 config.ValidationMode
	}{
		{name: "literal without Operations", method: "PUT", path: "/items/unavailable", status: 405},
		{name: "method is case sensitive", method: "get", path: "/items/current", status: 405, allow: []string{"DELETE", "GET"}, mode: config.Disabled},
		{name: "literal", method: "GET", path: "/items/%63urrent", operation: "currentItem"},
		{name: "method on selected literal", method: "PUT", path: "/items/current", status: 405, allow: []string{"DELETE", "GET"}},
		{name: "separator stays in segment", method: "PUT", path: "/items/a%2Fb", operation: "updateItem", value: "a/b"},
		{name: "decode once", method: "PUT", path: "/items/%252F", operation: "updateItem", value: "%2F"},
		{name: "escaped literal within a template", method: "PUT", path: "/items/m%65mber-ok", operation: "updateMemberItem", value: "ok"},
		{name: "captured value fails parameter validation", method: "PUT", path: "/items/m%65mber-bad", operation: "updateMemberItem", value: "bad", status: 400},
		{name: "reject undeclared server prefix", method: "PUT", path: "/items/items/%252F", status: 404},
		{name: "unknown path", method: "GET", path: "/missing", status: 404},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := service.ValidateRequest(httptest.NewRequest(tt.method, tt.path, nil), tt.mode)
			status := 0
			if result.Problem != nil {
				status = result.Problem.Status
			}
			if status != tt.status || !slices.Equal(result.Match.Allow, tt.allow) {
				t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
			}
			if tt.operation != "" && (result.Match.Operation == nil || result.Match.Operation.Anchor() != tt.operation ||
				result.Match.PathParameters["item"] != tt.value) {
				t.Errorf("match = %+v, want %s capturing %q", result.Match, tt.operation, tt.value)
			}
		})
	}
}

func inboundService(t *testing.T, config, contract string) *application.Service {
	t.Helper()
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n"+config)
	if err := os.WriteFile(filepath.Join(root, "contract.yaml"), []byte(contract), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := application.LoadService(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	return service
}

func TestInboundCredentialPresenceAndModes(t *testing.T) {
	const contract = `openapi: 3.1.0
info: {title: Members, version: '1'}
security:
  - bearer: []
    header: []
  - basic: []
    query: []
    cookie: []
paths:
  /members:
    get:
      operationId: listMembers
      parameters:
        - {name: limit, in: query, schema: {type: integer}}
      responses: {'200': {description: OK}}
  /public:
    get:
      security: []
      responses: {'200': {description: OK}}
  /optional:
    get:
      security: [{}, {bearer: []}]
      responses: {'200': {description: OK}}
  /oauth:
    get:
      security: [{oauth: [read]}]
      responses: {'200': {description: OK}}
  /oidc:
    get:
      security: [{oidc: []}]
      responses: {'200': {description: OK}}
components:
  securitySchemes:
    bearer: {type: http, scheme: bearer}
    basic: {type: http, scheme: basic}
    header: {type: apiKey, in: header, name: X-Key}
    query: {type: apiKey, in: query, name: queryKey}
    cookie: {type: apiKey, in: cookie, name: cookieKey}
    oauth:
      type: oauth2
      flows:
        clientCredentials:
          tokenUrl: https://example.test/token
          scopes: {read: Read}
    oidc: {type: openIdConnect, openIdConnectUrl: 'https://example.test/discover'}
`
	strict := inboundService(t, "", contract)
	overridden := inboundService(t, "validation: {mode: disabled}\noperations: {listMembers: {validationMode: warning}}\n", contract)
	securityOff := inboundService(t, "validation: {security: off}\n", contract)
	for _, tt := range []struct {
		name, path, authorization, header, cookie string
		service                                   *application.Service
		mode                                      config.ValidationMode
		wantMode                                  config.ValidationMode
		status, violations                        int
	}{
		{name: "Bearer and header", path: "/members", authorization: "bEaReR token", header: "key"},
		{name: "Bearer alone", path: "/members", authorization: "Bearer token", status: 401, violations: 1},
		{name: "blank Bearer", path: "/members", authorization: "Bearer    ", header: "key", status: 401, violations: 1},
		{name: "blank header", path: "/members", authorization: "Bearer token", header: "  ", status: 401, violations: 1},
		{name: "Basic and query and cookie", path: "/members?queryKey=key", authorization: "BASIC user", cookie: "key"},
		{name: "blank query", path: "/members?queryKey=%20", authorization: "Basic user", cookie: "key", status: 401, violations: 1},
		{name: "blank cookie", path: "/members?queryKey=key", authorization: "Basic user", cookie: "", status: 401, violations: 1},
		{name: "wrong scheme", path: "/members?queryKey=key", authorization: "Digest user", cookie: "key", status: 401, violations: 1},
		{name: "explicit empty override", path: "/public"},
		{name: "anonymous alternative", path: "/optional"},
		{name: "OAuth uses Bearer", path: "/oauth", authorization: "Bearer token"},
		{name: "OpenID Connect uses Bearer", path: "/oidc", authorization: "Bearer token"},
		{name: "OpenID Connect rejects Basic", path: "/oidc", authorization: "Basic user", status: 401, violations: 1},
		{name: "Operation takes precedence", path: "/members?limit=invalid", service: overridden, mode: config.Strict, wantMode: config.Warning, violations: 2},
		{name: "CLI takes precedence", path: "/members?limit=invalid", mode: config.Warning, wantMode: config.Warning, violations: 2},
		{name: "CLI skips enforcement", path: "/members?limit=invalid", mode: config.Disabled, wantMode: config.Disabled},
		{name: "security off keeps Contract enforcement", path: "/members?limit=invalid", service: securityOff, status: 400, violations: 1},
		{name: "security off accepts no credentials", path: "/members", service: securityOff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			service := tt.service
			if service == nil {
				service = strict
			}
			mode := tt.wantMode
			if mode == "" {
				mode = config.Strict
			}
			request := httptest.NewRequest("GET", tt.path, nil)
			request.Header.Set("Authorization", tt.authorization)
			request.Header.Set("X-Key", tt.header)
			request.AddCookie(&http.Cookie{Name: "cookieKey", Value: tt.cookie})
			result := service.ValidateRequest(request, tt.mode)
			status := 0
			if result.Problem != nil {
				status = result.Problem.Status
			}
			if status != tt.status || result.Mode != mode || len(result.Violations) != tt.violations {
				t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
			}
			if tt.status == 401 && (result.Problem.Type != "https://specmoor.dev/problems/authentication-required" ||
				result.Violations[0].Kind != validation.CredentialViolation) {
				t.Errorf("credential rejection = %+v", result.Problem)
			}
		})
	}
}

func TestInboundSafeContractViolations(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			const contract = `
info: {title: Members, version: '1'}
paths:
  /members/{id}:
    put:
      operationId: updateMember
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
        - {$ref: 'parameters.yaml#/Trace'}
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: 'schemas.json#/Input'}
      responses: {'200': {description: OK}}
`
			root := t.TempDir()
			writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n")
			for name, data := range map[string]string{
				"contract.yaml":   "openapi: " + version + "\n" + contract,
				"parameters.yaml": "Trace:\n  name: X-Trace\n  in: header\n  schema:\n    type: string\n    format: uuid\n",
				"schemas.json": `{
  "Input": {
    "type": "object",
    "required": ["records", "assigned"],
    "properties": {
      "assigned": {"type": "string", "readOnly": true},
      "records": {"type": "array", "items": {"$ref": "records.json#/Entry"}},
      "metadata": {"type": "object", "additionalProperties": {"type": "integer"}},
      "restricted": {"type": "object", "additionalProperties": false}
    }
  }
}`,
				"records.json": `{
  "Entry": {
    "type": "object",
    "properties": {
      "a/b~c": {"type": "integer"},
      "derived": {"type": "string", "readOnly": true}
    }
  }
}`,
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

			t.Run("warning keeps schema and readOnly findings", func(t *testing.T) {
				body := `{"records":[{"a/b~c":"private-typed"}],"assigned":"private-readonly"}`
				request := httptest.NewRequest(http.MethodPut, "/members/7", strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				result := service.ValidateRequest(request, config.Warning)
				if result.Err != nil || result.Problem != nil {
					t.Fatalf("warning request did not continue, error = %v, Problem = %+v", result.Err, result.Problem)
				}
				var pointers []string
				for _, violation := range result.Violations {
					if violation.Kind != validation.BodyViolation || violation.Pointer == nil {
						t.Fatalf("unexpected violation %+v", violation)
					}
					pointers = append(pointers, *violation.Pointer)
				}
				slices.Sort(pointers)
				if want := []string{"/assigned", "/records/0/a~1b~0c"}; !slices.Equal(pointers, want) {
					t.Errorf("warning pointers = %q, want %q", pointers, want)
				}
				report, err := json.Marshal(result)
				if err != nil || strings.Contains(string(report), "private-") {
					t.Fatalf("unsafe validation report %s, error %v", report, err)
				}
			})

			for _, tt := range []struct {
				name, body, media, trace, pointer, parameter, location, file string
				status, line, column                                         int
				kind                                                         validation.ViolationKind
			}{
				{name: "valid extra property and ordinary header", body: `{"records":[{"a/b~c":1}],"extra":"private-extra"}`},
				{name: "referenced keyword and escaped pointer", body: `{"records":[{"a/b~c":"private-typed"}]}`, pointer: "/records/0/a~1b~0c", file: "records.json", line: 5, column: 25, status: 400, kind: validation.BodyViolation},
				{name: "readOnly", body: `{"records":[],"assigned":"private-readonly"}`, pointer: "/assigned", file: "schemas.json", line: 6, column: 50, status: 400, kind: validation.BodyViolation},
				{name: "nested readOnly", body: `{"records":[{"derived":"private-readonly"}]}`, pointer: "/records/0/derived", file: "records.json", line: 6, column: 49, status: 400, kind: validation.BodyViolation},
				{name: "dynamic names are private", body: `{"records":[],"metadata":{"private-key":"private-value","98765431":"private-value"}}`, pointer: "/metadata", file: "schemas.json", status: 400, kind: validation.BodyViolation},
				{name: "schema-backed extra property violation", body: `{"records":[],"restricted":{"private-key":"private-value"}}`, pointer: "/restricted", file: "schemas.json", status: 400, kind: validation.BodyViolation},
				{name: "external parameter", body: `{"records":[]}`, trace: "private-bad-header", parameter: "X-Trace", location: "header", file: "parameters.yaml", status: 400, kind: validation.ParameterViolation},
				{name: "private decoder error", body: `{"records": "private-malformed"`, status: 400, kind: validation.BodyViolation},
				{name: "private media type", body: "private-body", media: "text/private-media", file: "contract.yaml", status: 415, kind: validation.MediaTypeViolation},
			} {
				t.Run(tt.name, func(t *testing.T) {
					request := httptest.NewRequest("PUT", "/members/private-path?key=private-query", strings.NewReader(tt.body))
					media := tt.media
					if media == "" {
						media = "application/json"
					}
					request.Header.Set("Content-Type", media)
					request.Header.Set("X-Unspecified", "private-header")
					request.Header.Set("Authorization", "Bearer private-credential")
					if tt.trace != "" {
						request.Header.Set("X-Trace", tt.trace)
					}
					result := service.ValidateRequest(request, "")
					if body, err := io.ReadAll(request.Body); err != nil || string(body) != tt.body {
						t.Fatalf("request body was consumed by validation, read error %v", err)
					}
					if tt.status == 0 {
						if result.Problem != nil || len(result.Violations) != 0 {
							t.Fatalf("valid request produced %+v", result.Problem)
						}
						return
					}
					if result.Problem == nil || result.Problem.Status != tt.status || len(result.Violations) == 0 {
						t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
					}
					violation := result.Violations[0]
					if violation.Kind != tt.kind || violation.Direction != "inbound" ||
						violation.ParameterName != tt.parameter || violation.ParameterLocation != tt.location ||
						(tt.pointer != "" && (violation.Pointer == nil || *violation.Pointer != tt.pointer)) {
						t.Fatalf("unexpected violation %+v", violation)
					}
					if tt.file != "" && (violation.SpecFile != tt.file || violation.SpecLine <= 0 || violation.SpecColumn <= 0) {
						t.Errorf("expected source location in %s, got %+v", tt.file, violation)
					}
					if tt.line > 0 && (violation.SpecLine != tt.line || violation.SpecColumn != tt.column) {
						t.Errorf("expected location %s:%d:%d, got %+v", tt.file, tt.line, tt.column, violation)
					}
					report, err := json.Marshal(result)
					if err != nil || strings.Contains(string(report), "private-") || strings.Contains(string(report), "98765431") {
						t.Fatalf("unsafe validation report %s, error %v", report, err)
					}
				})
			}
		})
	}
}

func TestInboundObjectParameterLocations(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items:
    get:
      parameters:
        - name: X-Object
          in: header
          schema: {type: object, properties: {count: {type: integer, minimum: 5}}}
        - name: session
          in: cookie
          explode: false
          schema: {type: object, properties: {count: {type: integer, minimum: 5}}}
      responses: {'200': {description: OK}}
`)
	for _, serialized := range []string{"count,5", "count,2"} {
		request := httptest.NewRequest(http.MethodGet, "/items", nil)
		request.Header.Set("x-object", serialized)
		request.Header.Set("Cookie", `session="`+serialized+`"`)
		result := service.ValidateRequest(request, "")
		if serialized == "count,5" {
			if result.Problem != nil || len(result.Violations) != 0 {
				t.Fatalf("valid object parameters returned %+v", result.Problem)
			}
			continue
		}
		if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 2 {
			t.Fatalf("Problem = %+v, violations = %+v", result.Problem, result.Violations)
		}
		for i, want := range []struct {
			name, location string
			line           int
		}{{"session", "cookie", 10}, {"X-Object", "header", 7}} {
			got := result.Violations[i]
			if got.ParameterName != want.name || got.ParameterLocation != want.location ||
				got.SpecFile != "contract.yaml" || got.SpecLine != want.line || got.SpecColumn <= 0 {
				t.Errorf("violation = %+v, want %s in %s on line %d", got, want.name, want.location, want.line)
			}
		}
		report, err := json.Marshal(result.Problem)
		if err != nil || strings.Contains(string(report), serialized) {
			t.Fatalf("unsafe Problem %s, error %v", report, err)
		}
	}
}

func TestInboundOperationParameterOverrides(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items/{id}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: integer}}
      - {name: key, in: query, schema: {type: integer}}
      - {name: X-Key, in: header, schema: {type: integer}}
      - {name: inherited, in: query, required: true, schema: {type: string}}
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
        - {name: key, in: query, schema: {type: string, enum: [item]}}
        - {name: X-Key, in: header, schema: {type: string}}
      responses: {'200': {description: OK}}
    delete:
      responses: {'204': {description: Deleted}}
`)
	for _, tt := range []struct {
		name, method, target, header, parameter string
		line                                    int
	}{
		{"Operation overrides each matching name and location", "GET", "/items/abc?key=item&inherited=yes", "text", "", 0},
		{"override location", "GET", "/items/abc?key=other&inherited=yes", "text", "key", 13},
		{"unshadowed declaration", "GET", "/items/abc?key=item", "text", "inherited", 9},
		{"other Operation inherits original declaration", "DELETE", "/items/abc?key=123&inherited=yes", "123", "id", 6},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, tt.target, nil)
			request.Header.Set("X-Key", tt.header)
			result := service.ValidateRequest(request, "")
			if tt.line == 0 {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
			}
			got := result.Violations[0]
			if got.ParameterName != tt.parameter || got.SpecLine != tt.line || got.SpecFile != "contract.yaml" {
				t.Fatalf("violation = %+v, want parameter %s on line %d", got, tt.parameter, tt.line)
			}
		})
	}
}

func TestInboundBodyPresenceAndMedia(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /required:
    post:
      parameters:
        - {name: q, in: query, required: true, schema: {type: string}}
      requestBody:
        required: true
        content:
          application/json: {}
      responses: {'200': {description: OK}}
  /optional:
    post:
      requestBody:
        content:
          application/json:
            schema: {type: object, required: [name]}
          application/x-unknown:
            schema: {type: object}
      responses: {'200': {description: OK}}
  /standard:
    post:
      requestBody:
        content:
          text/plain:
            schema: {type: string, enum: [allowed]}
          text/html:
            schema: {type: string, enum: ['<b>allowed</b>']}
          text/*:
            schema: {type: string, enum: [allowed]}
          text/x-json:
            schema: {type: object, required: [label], properties: {label: {type: string}}}
          application/xml:
            schema: {type: object, required: [label], properties: {label: {type: string}}}
          application/x-www-form-urlencoded:
            schema: {type: object, properties: {assigned: {type: string, readOnly: true}}}
      responses: {'200': {description: OK}}
`)
	for _, tt := range []struct {
		name, target, media, body string
		status, findings          int
	}{
		{"required body without media", "/required?q=present", "", "", 400, 1},
		{"required body without schema", "/required", "application/json", "", 400, 2},
		{"required body present", "/required?q=present", "application/json", `"payload"`, 0, 0},
		{"unquoted string without schema", "/required?q=present", "application/json", "payload", 400, 1},
		{"optional body absent", "/optional", "application/json", "", 0, 0},
		{"optional body present without media", "/optional", "", "{}", 415, 1},
		{"optional body present with unsupported media", "/optional", "text/plain", "{}", 415, 1},
		{"declared media has no schema decoder", "/optional", "application/x-unknown", "{}", 415, 1},
		{"optional body present with valid media", "/optional", "application/json", "{}", 400, 1},
		{"declared text matches", "/standard", "text/plain; charset=utf-8", "allowed", 0, 0},
		{"declared text fails its schema", "/standard", "text/plain", "private-text", 400, 1},
		{"declared HTML matches", "/standard", "text/html", "<b>allowed</b>", 0, 0},
		{"declared HTML uses its specific schema", "/standard", "text/html", "allowed", 400, 1},
		{"declared text range matches", "/standard", "text/markdown", "allowed", 0, 0},
		{"declared text range fails its schema", "/standard", "text/markdown", "private-text", 400, 1},
		{"legacy text JSON rejects invalid UTF-8", "/standard", "text/x-json", "{\"label\":\"private-\xff\"}", 400, 1},
		{"legacy text JSON matches", "/standard", "text/x-json", `{"label":"allowed"}`, 0, 0},
		{"declared XML matches", "/standard", "application/xml", "<record><label>allowed</label></record>", 0, 0},
		{"declared XML is malformed", "/standard", "application/xml", "<private-xml", 400, 1},
		{"declared form matches", "/standard", "application/x-www-form-urlencoded", "label=allowed", 0, 0},
		{"declared form has a read-only field", "/standard", "application/x-www-form-urlencoded", "assigned=private-assigned", 400, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest("POST", tt.target, io.NopCloser(strings.NewReader(tt.body)))
			if tt.media != "" {
				request.Header.Set("Content-Type", tt.media)
			}
			result := service.ValidateRequest(request, "")
			status := 0
			if result.Problem != nil {
				status = result.Problem.Status
			}
			if status != tt.status || len(result.Violations) != tt.findings {
				t.Errorf("result = %+v, Problem = %+v", result, result.Problem)
			}
			report, err := json.Marshal(result)
			if err != nil || strings.Contains(string(report), "private-") {
				t.Fatalf("unsafe validation report %s, error %v", report, err)
			}
			got, err := io.ReadAll(request.Body)
			if err != nil || string(got) != tt.body {
				t.Fatalf("body = %q, error = %v, want %q", got, err, tt.body)
			}
		})
	}
}

func TestInboundComposedReadOnly(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := inboundService(t, "", "openapi: "+version+`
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
                composed:
                  anyOf:
                    - type: array
                      items:
                        type: object
                        properties:
                          "u']v/~": {type: string, readOnly: true}
                    - type: string
                scalar:
                  allOf:
                    - {type: string, readOnly: true}
                chosen:
                  oneOf:
                    - type: object
                      required: [label]
                      properties:
                        label: {type: string}
                        handle: {type: string, readOnly: true}
                    - type: object
                      required: [num]
                      properties:
                        num: {type: integer}
                        handle: {type: string}
                dynamic:
                  type: object
                  additionalProperties:
                    type: object
                    properties:
                      assigned: {type: string, readOnly: true}
      responses: {'200': {description: OK}}
`)
			for _, tt := range []struct {
				name, body, pointer string
				line                int
			}{
				{"array branch", `{"composed":[{"u']v/~":"private"}]}`, "/composed/0/u']v~1~0", 18},
				{"scalar composition", `{"scalar":"private"}`, "/scalar", 22},
				{"active oneOf branch", `{"chosen":{"label":"text","handle":"private"}}`, "/chosen/handle", 29},
				{"inactive oneOf branch", `{"chosen":{"num":1,"handle":"allowed"}}`, "", 0},
				{"ambiguous oneOf selects no branch", `{"chosen":{"label":"text","num":1,"handle":"allowed"}}`, "/chosen", 25},
				{"dynamic key stays private", `{"dynamic":{"private-key":{"assigned":"private"}}}`, "/dynamic", 40},
				{"nonarray branch", `{"composed":"allowed"}`, "", 0},
			} {
				t.Run(tt.name, func(t *testing.T) {
					t.Parallel()
					request := httptest.NewRequest("POST", "/items", strings.NewReader(tt.body))
					request.Header.Set("Content-Type", "application/json")
					got := service.ValidateRequest(request, "")
					if tt.line == 0 {
						if got.Problem != nil || len(got.Violations) != 0 {
							t.Fatalf("result = %+v, Problem = %+v", got, got.Problem)
						}
						return
					}
					if got.Problem == nil || got.Problem.Status != http.StatusBadRequest || len(got.Violations) != 1 {
						t.Fatalf("result = %+v, Problem = %+v", got, got.Problem)
					}
					item := got.Violations[0]
					if item.Pointer == nil || *item.Pointer != tt.pointer || item.SpecFile != "contract.yaml" || item.SpecLine != tt.line {
						t.Errorf("violation = %+v, want pointer %q at line %d", item, tt.pointer, tt.line)
					}
				})
			}
		})
	}
}

func TestInboundReadOnlyInRecursiveRequest(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items:
    post:
      requestBody:
        content:
          application/vnd.items+json:
            schema: {$ref: '#/components/schemas/Item'}
      responses: {'200': {description: OK}}
components:
  schemas:
    Item:
      type: object
      properties:
        child: {$ref: '#/components/schemas/Item'}
        data:
          anyOf:
            - type: object
              properties:
                assigned: {type: string, readOnly: true}
            - type: string
`)
	for _, tt := range []struct {
		body, pointer string
	}{
		{`{"child":{"data":"writable"}}`, ""},
		{`{"child":{"data":{"assigned":"private"}}}`, "/child/data/assigned"},
	} {
		request := httptest.NewRequest("POST", "/items", strings.NewReader(tt.body))
		request.Header.Set("Content-Type", "application/vnd.items+json; charset=utf-8")
		got := service.ValidateRequest(request, "")
		if tt.pointer == "" {
			if got.Problem != nil || len(got.Violations) != 0 {
				t.Fatalf("result = %+v, Problem = %+v", got, got.Problem)
			}
			continue
		}
		if got.Problem == nil || got.Problem.Status != http.StatusBadRequest || len(got.Violations) != 1 {
			t.Fatalf("result = %+v, Problem = %+v", got, got.Problem)
		}
		item := got.Violations[0]
		if item.Pointer == nil || *item.Pointer != tt.pointer || item.SpecFile != "contract.yaml" || item.SpecLine != 21 {
			t.Errorf("violation = %+v, want pointer %q at contract.yaml:21", item, tt.pointer)
		}
	}
}

func TestInboundReadOnlyInSchemaApplicators(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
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
                contained:
                  type: array
                  contains:
                    type: object
                    required: [inGroup]
                    properties:
                      inGroup: {const: true}
                      assigned: {type: string, readOnly: true}
                  unevaluatedItems: {$ref: '#/components/schemas/Remaining'}
                composed:
                  type: object
                  allOf:
                    - properties:
                        declared: {type: object}
                  unevaluatedProperties: {$ref: '#/components/schemas/Remaining'}
      responses: {'200': {description: OK}}
components:
  schemas:
    Remaining:
      type: object
      properties:
        newAssigned: {type: string, readOnly: true}
`)
	for _, tc := range []struct {
		name, body, pointer string
	}{
		{"contains uses its matching item", `{"contained":[{"inGroup":true,"assigned":"private-value"}]}`, "/contained/0/assigned"},
		{"contains ignores a nonmatching item", `{"contained":[{"inGroup":true},{"inGroup":false,"assigned":"allowed"}]}`, ""},
		{"contains already evaluated the matching item", `{"contained":[{"inGroup":true,"newAssigned":"allowed"}]}`, ""},
		{"unevaluatedItems uses the remaining item", `{"contained":[{"inGroup":true},{"newAssigned":"private-value"}]}`, "/contained/1/newAssigned"},
		{"allOf already evaluated the declared property", `{"composed":{"declared":{"newAssigned":"allowed"}}}`, ""},
		{"unevaluatedProperties uses the remaining property", `{"composed":{"declared":{},"private-key":{"newAssigned":"private-value"}}}`, "/composed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest("POST", "/items", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			result := service.ValidateRequest(request, "")
			if tc.pointer == "" {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
			}
			item := result.Violations[0]
			if item.Pointer == nil || *item.Pointer != tc.pointer || item.SpecFile != "contract.yaml" || item.SpecLine == 0 || item.SpecColumn == 0 {
				t.Errorf("violation = %+v, want pointer %q and a Contract location", item, tc.pointer)
			}
			report, err := json.Marshal(result)
			if err != nil || strings.Contains(string(report), "private-") {
				t.Fatalf("unsafe validation report %s, error %v", report, err)
			}
		})
	}
}

func TestInboundSafeSelectorsInArrayUnions(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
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
                nullable:
                  type: [array, 'null']
                  items:
                    type: object
                    properties:
                      "u']v/~": {type: string, readOnly: true}
                      count: {type: integer}
                mixed:
                  type: [array, object]
                  items: {type: integer}
                  additionalProperties: {type: integer}
      responses: {'200': {description: OK}}
`)
	for _, tt := range []struct {
		name, body, pointer string
		line                int
	}{
		{"readOnly with delimiter", `{"nullable":[{"u']v/~":"private"}]}`, "/nullable/0/u']v~1~0", 17},
		{"schema error with array index", `{"nullable":[{"count":"private"}]}`, "/nullable/0/count", 18},
		{"numeric object key stays private", `{"mixed":{"987654321":"private"}}`, "/mixed", 22},
		{"numeric array index", `{"mixed":["private"]}`, "/mixed/0", 21},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest("POST", "/items", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			got := service.ValidateRequest(request, "")
			if got.Problem == nil || got.Problem.Status != http.StatusBadRequest || len(got.Violations) != 1 {
				t.Fatalf("result = %+v, Problem = %+v", got, got.Problem)
			}
			item := got.Violations[0]
			if item.Pointer == nil || *item.Pointer != tt.pointer || item.SpecFile != "contract.yaml" || item.SpecLine != tt.line {
				t.Errorf("violation = %+v, want pointer %q at line %d", item, tt.pointer, tt.line)
			}
		})
	}
}

func TestInboundConditionalBodyPointers(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              if:
                required: [enabled]
              then:
                properties:
                  "conditional/a~b": {type: integer}
                  record:
                    properties:
                      "nested/a~b": {type: integer}
              else:
                properties:
                  "fallback/a~b": {type: integer}
                patternProperties:
                  "^private-": {type: integer}
              dependentSchemas:
                trigger:
                  properties:
                    "dependent/a~b": {type: integer}
              properties:
                record: {type: object}
      responses: {'200': {description: OK}}
`)
	for _, tt := range []struct {
		name, body, pointer string
		line                int
	}{
		{"then", `{"enabled":true,"conditional/a~b":"private-value"}`, "/conditional~1a~0b", 15},
		{"then extends a declared object", `{"enabled":true,"record":{"nested/a~b":"private-value"}}`, "/record/nested~1a~0b", 18},
		{"else", `{"fallback/a~b":"private-value"}`, "/fallback~1a~0b", 21},
		{"dependent schema", `{"trigger":true,"dependent/a~b":"private-value"}`, "/dependent~1a~0b", 27},
		{"pattern key stays private", `{"private-key":"private-value"}`, "", 10},
		{"inactive schemas allow properties", `{"conditional/a~b":"allowed","dependent/a~b":"allowed"}`, "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			result := service.ValidateRequest(request, "")
			if tt.line == 0 {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("result = %+v, Problem = %+v", result, result.Problem)
			}
			item := result.Violations[0]
			if item.Pointer == nil {
				t.Fatal("violation is missing a pointer")
			}
			if *item.Pointer != tt.pointer || item.SpecFile != "contract.yaml" || item.SpecLine != tt.line || item.SpecColumn == 0 {
				t.Errorf("pointer = %q at %s:%d:%d, want %q at contract.yaml:%d", *item.Pointer, item.SpecFile, item.SpecLine, item.SpecColumn, tt.pointer, tt.line)
			}
			report, err := json.Marshal(result)
			if err != nil || strings.Contains(string(report), "private-") {
				t.Fatalf("unsafe validation report %s, error %v", report, err)
			}
		})
	}
}

func TestInboundBodyPointersUnderArrayApplicators(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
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
                contained:
                  type: array
                  contains:
                    type: object
                    required: ["a/b~c"]
                    properties:
                      "a/b~c": {type: integer}
                combined:
                  type: array
                  items: {type: object}
                  contains:
                    patternProperties:
                      "^private-": {type: integer}
                    properties:
                      "a/b~c": {type: integer}
                remaining:
                  type: array
                  prefixItems:
                    - {type: integer}
                  unevaluatedItems:
                    properties:
                      "a/b~c": {type: integer}
                mixed:
                  type: [array, object]
                  contains: {type: integer}
                  additionalProperties: {type: integer}
      responses: {'200': {description: OK}}
`)
	for _, tt := range []struct {
		name, body, pointer string
		line                int
	}{
		{"contains", `{"contained":[{"a/b~c":"private-value"}]}`, "/contained/0/a~1b~0c", 18},
		{"contains alongside items", `{"combined":[{"a/b~c":"private-value"}]}`, "/combined/0/a~1b~0c", 26},
		{"dynamic key stays private", `{"combined":[{"private-key":"private-value"}]}`, "/combined/0", 21},
		{"unevaluatedItems after prefixItems", `{"remaining":[1,{"a/b~c":"private-value"}]}`, "/remaining/1/a~1b~0c", 33},
		{"numeric object key stays private", `{"mixed":{"987654321":"private-value"}}`, "/mixed", 37},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			result := service.ValidateRequest(request, "")
			report, err := json.Marshal(result)
			if err != nil || strings.Contains(string(report), "private-") || strings.Contains(string(report), "987654321") {
				t.Fatalf("unsafe validation report %s, error %v", report, err)
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest {
				t.Fatalf("want a 400 Problem, got %s", report)
			}
			for _, item := range result.Violations {
				if item.Pointer != nil && *item.Pointer == tt.pointer && item.SpecFile == "contract.yaml" && item.SpecLine == tt.line && item.SpecColumn > 0 {
					return
				}
			}
			t.Errorf("want pointer %q at contract.yaml:%d in %s", tt.pointer, tt.line, report)
		})
	}
}
