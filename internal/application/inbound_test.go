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
	}{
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
			result := service.ValidateRequest(httptest.NewRequest(tt.method, tt.path, nil), "")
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
