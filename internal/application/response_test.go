package application_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/validation"
)

const responseContract = `openapi: VERSION
info: {title: Members, version: '1'}
paths:
  /members/{id}:
    get:
      operationId: readMember
      responses:
        '200': {$ref: './responses.yaml#/Member'}
        '202':
          description: Accepted
          content:
            text/plain:
              schema: {type: string, minLength: 3}
        '204':
          description: Empty
          headers:
            X-Trace: {$ref: './responses.yaml#/Trace'}
        '2XX':
          description: Success
          content:
            application/json:
              schema: {type: integer}
        default:
          description: Fallback
          content:
            application/json:
              schema: {type: boolean}
  /profiles:
    get:
      operationId: readProfile
      responses:
        '200':
          description: Profile-dependent response
          content:
            application/json;profile=a:
              schema: {type: integer}
            application/json;profile=b:
              schema: {type: object}
            'application/*':
              schema: {type: boolean}
  /counter:
    get:
      operationId: readCounter
      responses:
        default:
          description: Counter snapshot
          content:
            text/plain:
              schema: {type: integer, minimum: 10}
  /undeclared:
    get:
      operationId: readUndeclared
      responses:
        '200': {description: Empty}
`

func responseService(t *testing.T, version, config string) *application.Service {
	t.Helper()
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n"+config)
	for name, data := range map[string]string{
		"contract.yaml": strings.Replace(responseContract, "VERSION", version, 1),
		"responses.yaml": `Member:
  description: Success
  headers:
    X-Trace: {$ref: '#/Trace'}
  content:
    application/json:
      schema: {$ref: './schemas.json#/Member'}
    application/*:
      schema: {type: integer}
Trace:
  required: true
  schema: {$ref: './schemas.json#/Trace'}
`,
		"schemas.json": `{
  "Member": {
    "type": "object",
    "required": ["display", "private/key~value", "id"],
    "properties": {
      "display": {"type": "string"},
      "private/key~value": {"type": "string", "writeOnly": true},
      "id": {"type": "string", "format": "uuid", "readOnly": true}
    }
  },
  "Trace": {"type": "integer", "minimum": 10}
}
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
	return service
}

const validMemberResponse = `{"id":"123e4567-e89b-12d3-a456-426614174000","display":"Mi","extra":"permitted"}`

func TestResponsePortChecksWireStatusHeadersAndBody(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
			live := service.ValidateRequest(request, "")
			offline, ok := service.Contract.ResolveOperation("readMember")
			if !ok || live.Match.Operation == nil || live.Problem != nil {
				t.Fatalf("Operation lookup failed: %+v", live)
			}

			for _, tc := range []struct {
				name, media, trace, body string
				status                   int
				kind                     validation.ViolationKind
				pointer, parameter, file string
			}{
				{name: "read-only and additional properties allowed", status: 200, media: "application/json; charset=utf-8", trace: "12", body: validMemberResponse},
				{name: "write-only nested name has escaped pointer", status: 200, media: "application/json", trace: "12",
					body: `{"id":"123e4567-e89b-12d3-a456-426614174000","display":"Mi","private/key~value":"raw-private"}`,
					kind: validation.BodyViolation, pointer: "/private~1key~0value", file: "schemas.json"},
				{name: "exact declaration and media win over range", status: 200, media: "application/json", trace: "12", body: `7`, kind: validation.BodyViolation, file: "schemas.json"},
				{name: "JSON null goes through schema validation", status: 200, media: "application/json", trace: "12", body: `null`, kind: validation.BodyViolation, file: "schemas.json"},
				{name: "declared media requires a valid JSON body", status: 200, media: "application/json", trace: "12", body: "", kind: validation.BodyViolation, file: "schemas.json"},
				{name: "malformed bytes never surface in diagnostics", status: 200, media: "application/json", trace: "12", body: "raw-private", kind: validation.BodyViolation, file: "schemas.json"},
				{name: "format assertions", status: 200, media: "application/json", trace: "12", body: `{"id":"raw-private","display":"Mi"}`,
					kind: validation.BodyViolation, pointer: "/id", file: "schemas.json"},
				{name: "wrong field type from external schema", status: 200, media: "application/json", trace: "12", body: `{"id":"123e4567-e89b-12d3-a456-426614174000","display":9}`,
					kind: validation.BodyViolation, pointer: "/display", file: "schemas.json"},
				{name: "content type wildcard", status: 200, media: "application/vnd.member+json", trace: "12", body: `9`},
				{name: "media declared for another status is invalid", status: 200, media: "text/plain", trace: "12", body: "plain", kind: validation.MediaTypeViolation, file: "responses.yaml"},
				{name: "exact response validates actual text bytes", status: 202, media: "text/plain", body: "plain"},
				{name: "wrong plain text fails its schema", status: 202, media: "text/plain", body: "ab", kind: validation.BodyViolation, file: "contract.yaml"},
				{name: "missing required header", status: 200, media: "application/json", body: validMemberResponse,
					kind: validation.ParameterViolation, parameter: "X-Trace", file: "responses.yaml"},
				{name: "header values checked against external constraints", status: 200, media: "application/json", trace: "9", body: validMemberResponse,
					kind: validation.ParameterViolation, parameter: "X-Trace", file: "schemas.json"},
				{name: "bodyless response still validates headers", status: 204, kind: validation.ParameterViolation, parameter: "X-Trace", file: "responses.yaml"},
				{name: "204 with declared header and no Content-Type", status: 204, trace: "12"},
				{name: "range covers wire status", status: 207, media: "application/json", body: `9`},
				{name: "range validates wire body", status: 207, media: "application/json", body: `true`, kind: validation.BodyViolation, file: "contract.yaml"},
				{name: "default covers wire status", status: 418, media: "application/json", body: `true`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					headers := http.Header{"X-Unspecified": {"raw-private"}}
					if tc.trace != "" {
						headers["x-trace"] = []string{tc.trace}
					}
					if tc.media != "" {
						headers["content-type"] = []string{tc.media}
					}

					liveFindings, err := service.ValidateResponse(live.Match.Operation, tc.status, headers, []byte(tc.body))
					if err != nil {
						t.Fatal(err)
					}
					offlineFindings, err := service.ValidateResponse(&offline, tc.status, headers, []byte(tc.body))
					if err != nil || !reflect.DeepEqual(liveFindings, offlineFindings) {
						t.Fatalf("live findings = %+v, offline = %+v, error = %v", liveFindings, offlineFindings, err)
					}
					if tc.kind == "" {
						if len(liveFindings) != 0 {
							t.Fatalf("valid wire response rejected: %+v", liveFindings)
						}
						return
					}
					if len(liveFindings) != 1 {
						t.Fatalf("findings = %+v, want one %s violation", liveFindings, tc.kind)
					}
					got := liveFindings[0]
					if got.Kind != tc.kind || got.Direction != validation.OutboundDirection || got.SpecFile != tc.file || got.SpecLine == 0 || got.SpecColumn == 0 {
						t.Fatalf("finding = %+v, want outbound %s with coordinates in %s", got, tc.kind, tc.file)
					}
					if tc.kind == validation.BodyViolation && (got.Pointer == nil || *got.Pointer != tc.pointer) {
						t.Errorf("body finding = %+v, want pointer %q", got, tc.pointer)
					}
					if got.ParameterName != tc.parameter || (tc.parameter != "" && got.ParameterLocation != "header") {
						t.Errorf("header finding = %+v, want header %q", got, tc.parameter)
					}
					projected, _ := json.Marshal(got)
					if strings.Contains(string(projected), "raw-private") || strings.Contains(string(projected), "X-Unspecified") {
						t.Errorf("diagnostic exposed wire data: %s", projected)
					}
				})
			}
			undeclared, _ := service.Contract.ResolveOperation("readUndeclared")
			findings, err := service.ValidateResponse(&undeclared, 418, nil, nil)
			if err != nil || len(findings) != 1 || findings[0].Kind != validation.StatusViolation {
				t.Errorf("undeclared status had findings %+v and error %v", findings, err)
			}
		})
	}
}

func TestResponsePortValidatesPlainTextScalarsOnDefaultOnlyOperation(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, ok := service.Contract.ResolveOperation("readCounter")
			if !ok {
				t.Fatal("missing default-only Operation")
			}
			selection, ok := op.SelectResponse(0, 0)
			if !ok || selection.Status != 200 || selection.Declaration.Key != "default" {
				t.Fatalf("default-only selection = %+v, %t", selection, ok)
			}
			headers := http.Header{"Content-Type": {"text/plain"}}
			accepted, err := service.ValidateResponse(&op, 503, headers, []byte("10"))
			if err != nil || len(accepted) != 0 {
				t.Fatalf("valid text/plain integer had violations %+v and error %v", accepted, err)
			}
			rejected, err := service.ValidateResponse(&op, 503, headers, []byte("9"))
			if err != nil || len(rejected) != 1 || rejected[0].Kind != validation.BodyViolation || rejected[0].SpecFile != "contract.yaml" {
				t.Fatalf("violations = %+v, error = %v, want a located numeric constraint violation", rejected, err)
			}
		})
	}
}

func TestResponsePortUsesTheNegotiatedMediaParameters(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, _ := service.Contract.ResolveOperation("readProfile")
			selection, _ := op.SelectResponse(0, 0)
			result := service.NegotiateResponse(&op, selection, []string{"application/json;profile=b"}, "", nil)
			if result.MediaType != "application/json;profile=b" || result.Problem != nil {
				t.Fatalf("negotiated media = %+v, want application/json;profile=b", result)
			}
			findings, err := service.ValidateResponse(&op, 200, http.Header{"Content-Type": {result.MediaType}}, []byte(`{}`))
			if err != nil || len(findings) != 0 {
				t.Fatalf("negotiated response rejected: %+v, %v", findings, err)
			}
			findings, err = service.ValidateResponse(&op, 200, http.Header{"Content-Type": {"application/json;profile=c"}}, []byte("true"))
			if err != nil || len(findings) != 0 {
				t.Fatalf("media wildcard fallback rejected: %+v, %v", findings, err)
			}
		})
	}
}
