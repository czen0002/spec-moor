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
            X-Count:
              content:
                text/plain; charset=utf-8:
                  schema: {type: integer, minimum: 10}
            X-Metadata:
              content:
                application/json:
                  schema:
                    type: object
                    properties:
                      amount: {$ref: './schemas.json#/Trace'}
                      secret: {$ref: './schemas.json#/Private'}
            X-Context:
              schema:
                anyOf:
                  - type: object
                    properties:
                      secret: {$ref: './schemas.json#/Private'}
                  - type: object
                    properties:
                      secret: {type: integer}
                  - type: string
                    pattern: '^(ordinary|secret,public)$'
            X-Simple:
              schema:
                type: object
                required: [amount]
                properties:
                  amount: {$ref: './schemas.json#/Trace'}
                  secret: {$ref: './schemas.json#/Private'}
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
  /assets:
    get:
      operationId: readAsset
      responses:
        '200':
          description: Asset bytes
          content:
            image/png:
              schema: {type: string, format: binary}
            application/vnd.specmoor.report:
              schema: {type: string, minLength: 3}
            application/vnd.specmoor.report+json:
              schema: {type: string, minLength: 3}
        '201':
          description: Asset metadata without a schema
          content:
            application/json: {}
            application/vnd.specmoor.report+json: {}
        '202':
          description: XML asset metadata
          content:
            application/xml:
              schema:
                type: object
                required: [title]
                properties:
                  title: {type: string}
            text/xml: {}
        '203':
          description: XML asset attributes
          content:
            application/xml:
              schema:
                type: object
                required: [title, category]
                properties:
                  title: {type: string}
                  category: {type: integer, minimum: 10, xml: {attribute: true, name: category-id}}
                  secret: {type: string, writeOnly: true, xml: {attribute: true}}
        '206':
          description: XML asset without public fields
          content:
            application/xml:
              schema:
                allOf:
                  - type: object
                    properties:
                      secret: {type: string, writeOnly: true, xml: {attribute: true, namespace: 'urn:specmoor:asset'}}
        '207':
          description: XML asset with an aliased element
          content:
            application/xml:
              schema:
                type: object
                required: [metadata]
                properties:
                  metadata:
                    type: object
                    xml: {name: asset-metadata, namespace: 'urn:specmoor:asset'}
                    required: [title]
                    properties:
                      title: {type: string, xml: {name: asset-title}}
        '208':
          description: XML asset with exactly one variant
          content:
            application/xml:
              schema:
                oneOf:
                  - type: object
                    required: [variant]
                    properties:
                      variant: {type: string, enum: [a]}
                      secret: {type: string, writeOnly: true, xml: {attribute: true}}
                  - type: object
                    required: [variant, secret]
                    properties:
                      variant: {type: string, enum: [b]}
                      secret: {type: string, minLength: 2, xml: {attribute: true}}
        '209':
          description: XML asset with matching variants
          content:
            application/xml:
              schema:
                anyOf:
                  - type: object
                    required: [variant]
                    properties:
                      variant: {type: string, enum: [a]}
                      secret: {type: string, writeOnly: true, xml: {attribute: true}}
                  - type: object
                    required: [variant, secret]
                    properties:
                      variant: {type: string, enum: [b]}
                      secret: {type: string, minLength: 2, xml: {attribute: true}}
        '210':
          description: XML asset with wrapped lists
          content:
            application/xml:
              schema:
                type: object
                required: [items]
                properties:
                  items:
                    type: array
                    xml: {wrapped: true}
                    items: {type: string, enum: [one, two], xml: {name: item}}
                  numbers:
                    type: array
                    xml: {wrapped: true, name: counts}
                    items: {type: integer, minimum: 10}
        '211':
          description: XML asset with an unwrapped list
          content:
            application/xml:
              schema:
                type: object
                required: [items]
                properties:
                  items:
                    type: array
                    xml: {name: ignored}
                    items: {type: string, enum: [one, two], xml: {name: item, namespace: 'urn:specmoor:asset'}}
  /records:
    get:
      operationId: readRecord
      responses:
        '200':
          description: Composed properties
          content:
            application/json:
              schema:
                type: object
                properties:
                  direct:
                    type: object
                    required: [name, secret]
                    allOf:
                      - properties:
                          secret: {$ref: './schemas.json#/Private'}
                  composed:
                    type: object
                    properties:
                      secret: {$ref: './schemas.json#/Private'}
                    allOf:
                      - $ref: './schemas.json#/RecordRequired'
                  standalone: {$ref: './schemas.json#/RecordRequired'}
  /referenced:
    get:
      operationId: readReferenced
      responses:
        '200':
          description: Referenced schema
          content:
            application/json:
              schema:
                $ref: './schemas.json#/ReferencedResponse'
                description: Root reference with a sibling
                required: [trace]
  /variants:
    get:
      operationId: readVariant
      responses:
        '200':
          description: Variant-specific properties
          content:
            application/json:
              schema:
                type: object
                required: [trace, secret]
                properties:
                  trace: {type: string}
                oneOf:
                  - required: [variant]
                    properties:
                      variant: {enum: [a]}
                      secret: {$ref: './schemas.json#/Private'}
                  - required: [variant]
                    properties:
                      variant: {enum: [b]}
                      secret: {type: string, minLength: 2}
  /undeclared:
    get:
      operationId: readUndeclared
      responses:
        '200': {description: Empty}
`

const conditionalResponseContract = responseContract + `  /conditional-records:
    get:
      operationId: readConditionalRecord
      responses:
        '200':
          description: Conditional response properties
          content:
            application/json:
              schema:
                type: object
                required: [variant, trace, secret, token]
                properties:
                  variant: {enum: [a, b]}
                  trace: {type: string}
                if:
                  properties:
                    variant: {const: a}
                then:
                  properties:
                    secret: {$ref: './schemas.json#/Private'}
                    token: {type: string, minLength: 2}
                else:
                  properties:
                    secret: {type: string, minLength: 2}
                    token: {$ref: './schemas.json#/Private'}
        '201':
          description: Response property depends on variant presence
          content:
            application/json:
              schema:
                type: object
                required: [secret]
                dependentSchemas:
                  variant:
                    properties:
                      secret: {$ref: './schemas.json#/Private'}
`

func responseService(t *testing.T, version, config string) *application.Service {
	t.Helper()
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n"+config)
	definition := responseContract
	if version == "3.1.0" {
		definition = conditionalResponseContract
	}
	for name, data := range map[string]string{
		"contract.yaml": strings.Replace(definition, "VERSION", version, 1),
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
  "Trace": {"type": "integer", "minimum": 10},
  "Private": {"type": "string", "writeOnly": true},
  "RecordRequired": {"type": "object", "required": ["name", "secret"]},
  "ReferencedResponse": {
    "type": "object",
    "required": ["id"],
    "properties": {
      "id": {"type": "integer"},
      "secret": {"$ref": "#/Private", "description": "Property reference with a sibling"},
      "nested": {"$ref": "#/NestedResponse", "description": "Nested reference with a sibling"}
    }
  },
  "NestedResponse": {
    "type": "object",
    "required": ["name"],
    "properties": {
      "name": {"type": "string"},
      "secret": {"$ref": "#/Private"},
      "child": {"$ref": "#/NestedResponse", "description": "Recursive reference"}
    }
  }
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

func TestResponsePortValidatesFixtureBytesForDeclaredMedia(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, ok := service.Contract.ResolveOperation("readAsset")
			if !ok {
				t.Fatal("missing asset Operation")
			}
			for _, tc := range []struct {
				name, media, body string
				invalid           bool
			}{
				{name: "binary image", media: "image/png", body: "\x89PNG\r\n\x1a\n"},
				{name: "raw string", media: "application/vnd.specmoor.report", body: "report"},
				{name: "short raw string", media: "application/vnd.specmoor.report", body: "x", invalid: true},
				{name: "JSON string", media: "application/vnd.specmoor.report+json", body: `"report"`},
				{name: "valid UTF-8 JSON", media: "application/vnd.specmoor.report+json", body: `"café"`},
				{name: "invalid UTF-8 JSON", media: "application/vnd.specmoor.report+json", body: "\"bad\xff\"", invalid: true},
				{name: "malformed JSON", media: "application/vnd.specmoor.report+json", body: "report", invalid: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					headers := http.Header{"Content-Type": {tc.media}}
					findings, err := service.ValidateResponse(&op, 200, headers, []byte(tc.body))
					if err != nil {
						t.Fatal(err)
					}
					if !tc.invalid && len(findings) != 0 {
						t.Fatalf("valid Fixture bytes rejected: %+v", findings)
					}
					if tc.invalid && (len(findings) != 1 || findings[0].Kind != validation.BodyViolation || findings[0].SpecFile != "contract.yaml") {
						t.Fatalf("findings = %+v, want a located body violation", findings)
					}
				})
			}
		})
	}
}

func TestResponsePortValidatesScalarHeaderContentWithMediaParameters(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, _ := service.Contract.ResolveOperation("readMember")
			headers := http.Header{"X-Trace": {"12"}, "X-Count": {"11"}}
			findings, err := service.ValidateResponse(&op, 204, headers, nil)
			if err != nil || len(findings) != 0 {
				t.Fatalf("valid header rejected: %+v, %v", findings, err)
			}
			headers.Set("X-Count", "9")
			findings, err = service.ValidateResponse(&op, 204, headers, nil)
			if err != nil || len(findings) != 1 || findings[0].ParameterName != "X-Count" || findings[0].Kind != validation.ParameterViolation {
				t.Fatalf("findings = %+v, error = %v, want an X-Count header violation", findings, err)
			}
		})
	}
}

func TestResponsePortScopesWriteOnlyRequirementsAcrossAllOf(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, _ := service.Contract.ResolveOperation("readRecord")
			headers := http.Header{"Content-Type": {"application/json"}}
			for _, tc := range []struct {
				name, body, pointer, reason, file string
			}{
				{name: "omission in both directions", body: `{"direct":{"name":"one"},"composed":{"name":"two"},"standalone":{"name":"three","secret":"visible"}}`},
				{name: "unrelated requirement kept", body: `{"composed":{}}`, pointer: "/composed", reason: "A required property is missing.", file: "schemas.json"},
				{name: "shared requirement kept outside conjunction", body: `{"standalone":{"name":"three"}}`, pointer: "/standalone", reason: "A required property is missing.", file: "schemas.json"},
				{name: "write-only under allOf", body: `{"direct":{"name":"one","secret":"hidden"}}`, pointer: "/direct/secret", reason: "The response contains a write-only property.", file: "schemas.json"},
				{name: "write-only beside allOf", body: `{"composed":{"name":"two","secret":"hidden"}}`, pointer: "/composed/secret", reason: "The response contains a write-only property.", file: "schemas.json"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					findings, err := service.ValidateResponse(&op, 200, headers, []byte(tc.body))
					if err != nil {
						t.Fatal(err)
					}
					if tc.reason == "" {
						if len(findings) != 0 {
							t.Fatalf("valid response rejected: %+v", findings)
						}
						return
					}
					if len(findings) != 1 {
						t.Fatalf("findings = %+v, want one body violation at %s", findings, tc.pointer)
					}
					got := findings[0]
					if got.Kind != validation.BodyViolation || got.Pointer == nil || *got.Pointer != tc.pointer || got.Reason != tc.reason || got.SpecFile != tc.file {
						t.Fatalf("finding = %+v, want %q at %s in %s", got, tc.reason, tc.pointer, tc.file)
					}
				})
			}
		})
	}
}

func TestResponsePortPreservesWriteOnlyHeaderOrigin(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readMember")
	headers := http.Header{"X-Trace": {"12"}}
	for _, raw := range []string{"ordinary", "label,public", "secret,public", "secret,12"} {
		headers.Set("X-Context", raw)
		findings, err := service.ValidateResponse(&op, 204, headers, nil)
		if err != nil || len(findings) != 0 {
			t.Fatalf("valid header %q rejected: %+v, %v", raw, findings, err)
		}
	}

	headers.Set("X-Context", "secret,hidden")
	findings, err := service.ValidateResponse(&op, 204, headers, nil)
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings = %+v, error = %v, want one header violation", findings, err)
	}
	got := findings[0]
	if got.Kind != validation.ParameterViolation || got.ParameterName != "X-Context" || got.ParameterLocation != "header" ||
		got.Reason != "The response contains a write-only property." || got.SpecFile != "schemas.json" || got.SpecLine <= 0 || got.SpecColumn <= 0 {
		t.Fatalf("finding = %+v, want a write-only header violation at its external declaration", got)
	}
}

func TestResponsePortPreservesDecodedHeaderPropertyTypeOrigin(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readMember")
	headers := http.Header{"X-Trace": {"12"}, "X-Metadata": {`{"amount":"twelve"}`}}
	findings, err := service.ValidateResponse(&op, 204, headers, nil)
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings = %+v, error = %v, want one header violation", findings, err)
	}
	got := findings[0]
	if got.Kind != validation.ParameterViolation || got.ParameterName != "X-Metadata" || got.ParameterLocation != "header" ||
		got.SpecFile != "schemas.json" || got.SpecLine <= 0 || got.SpecColumn <= 0 {
		t.Fatalf("finding = %+v, want header property type violation at its external declaration", got)
	}
}

func TestResponsePortRetainsSchemaAndWriteOnlyFindingsForDecodedHeader(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readMember")
	for _, tc := range []struct {
		name, valid, invalid string
	}{
		{name: "X-Metadata", valid: `{"amount":12}`, invalid: `{"amount":1,"secret":"hidden"}`},
		{name: "X-Simple", valid: "amount,12", invalid: "amount,1,secret,hidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := http.Header{"X-Trace": {"12"}, tc.name: {tc.valid}}
			findings, err := service.ValidateResponse(&op, 204, headers, nil)
			if err != nil || len(findings) != 0 {
				t.Fatalf("valid header rejected: %+v, %v", findings, err)
			}

			headers.Set(tc.name, tc.invalid)
			findings, err = service.ValidateResponse(&op, 204, headers, nil)
			if err != nil || len(findings) != 2 {
				t.Fatalf("findings = %+v, error = %v, want both schema and write-only header violations", findings, err)
			}
			var schema, writeOnly bool
			for _, got := range findings {
				if got.Kind != validation.ParameterViolation || got.ParameterName != tc.name || got.ParameterLocation != "header" ||
					got.SpecFile != "schemas.json" || got.SpecLine <= 0 || got.SpecColumn <= 0 {
					t.Fatalf("finding = %+v, want a violation at its external declaration", got)
				}
				schema = schema || got.Reason == "The response header does not satisfy the Contract."
				writeOnly = writeOnly || got.Reason == "The response contains a write-only property."
			}
			if !schema || !writeOnly {
				t.Fatalf("findings = %+v, want both schema and write-only header violations", findings)
			}
		})
	}
}

func TestResponsePortValidatesReferencesWithSiblingKeywords(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readReferenced")
	headers := http.Header{"Content-Type": {"application/json"}}
	for _, tc := range []struct {
		name, body, pointer, reason, file string
	}{
		{name: "valid response", body: `{"id":1,"trace":"one","nested":{"name":"one","child":{"name":"two"}}}`},
		{name: "root sibling constraints", body: `{"id":1}`, reason: "A required property is missing.", file: "contract.yaml"},
		{name: "root reference constraints", body: `{"trace":"one"}`, reason: "A required property is missing.", file: "schemas.json"},
		{name: "nested reference constraints", body: `{"id":1,"trace":"one","nested":{}}`, pointer: "/nested", reason: "A required property is missing.", file: "schemas.json"},
		{name: "annotated property reference", body: `{"id":1,"trace":"one","secret":"hidden"}`, pointer: "/secret", reason: "The response contains a write-only property.", file: "schemas.json"},
		{name: "annotated nested reference", body: `{"id":1,"trace":"one","nested":{"name":"one","child":{"name":"two","secret":"hidden"}}}`, pointer: "/nested/child/secret", reason: "The response contains a write-only property.", file: "schemas.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := service.ValidateResponse(&op, 200, headers, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if len(findings) != 0 {
					t.Fatalf("valid response rejected: %+v", findings)
				}
				return
			}
			if len(findings) != 1 {
				t.Fatalf("findings = %+v, want one body violation at %s", findings, tc.pointer)
			}
			got := findings[0]
			if got.Kind != validation.BodyViolation || got.Pointer == nil || *got.Pointer != tc.pointer || got.Reason != tc.reason || got.SpecFile != tc.file {
				t.Fatalf("finding = %+v, want %q at %s in %s", got, tc.reason, tc.pointer, tc.file)
			}
		})
	}
}

func TestResponsePortScopesWriteOnlyRequirementsAcrossOneOf(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, _ := service.Contract.ResolveOperation("readVariant")
			headers := http.Header{"Content-Type": {"application/json"}}
			for _, tc := range []struct {
				name, body, reason, file string
			}{
				{name: "write-only field omitted", body: `{"variant":"a","trace":"ok"}`},
				{name: "ordinary field present", body: `{"variant":"b","trace":"ok","secret":"visible"}`},
				{name: "ordinary field omitted", body: `{"variant":"b","trace":"ok"}`, reason: "A required property is missing.", file: "contract.yaml"},
				{name: "unrelated required field omitted", body: `{"variant":"a"}`, reason: "A required property is missing.", file: "contract.yaml"},
				{name: "write-only field present", body: `{"variant":"a","trace":"ok","secret":"hidden"}`, reason: "The response contains a write-only property.", file: "schemas.json"},
				{name: "ordinary field violates branch constraint", body: `{"variant":"b","trace":"ok","secret":"s"}`, reason: "The value does not satisfy the Contract.", file: "contract.yaml"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					findings, err := service.ValidateResponse(&op, 200, headers, []byte(tc.body))
					if err != nil {
						t.Fatal(err)
					}
					if tc.reason == "" {
						if len(findings) != 0 {
							t.Fatalf("valid response rejected: %+v", findings)
						}
						return
					}
					for _, got := range findings {
						if got.Kind == validation.BodyViolation && got.Reason == tc.reason && got.SpecFile == tc.file {
							return
						}
					}
					t.Fatalf("findings = %+v, want %q in %s", findings, tc.reason, tc.file)
				})
			}
		})
	}
}

func TestResponsePortScopesWriteOnlyRequirementsAcrossConditionalBranches(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readConditionalRecord")
	headers := http.Header{"Content-Type": {"application/json"}}
	for _, tc := range []struct {
		name, body, reason, pointer string
	}{
		{name: "then property omitted", body: `{"variant":"a","trace":"ok","token":"public"}`},
		{name: "else property omitted", body: `{"variant":"b","trace":"ok","secret":"public"}`},
		{name: "ordinary property omitted", body: `{"variant":"b","trace":"ok"}`, reason: "A required property is missing."},
		{name: "unrelated property omitted", body: `{"variant":"a","token":"public"}`, reason: "A required property is missing."},
		{name: "ordinary property violates its schema", body: `{"variant":"a","trace":"ok","token":"x"}`, reason: "The value does not satisfy the Contract.", pointer: "/token"},
		{name: "write-only property present", body: `{"variant":"a","trace":"ok","token":"public","secret":"hidden"}`, reason: "The response contains a write-only property.", pointer: "/secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := service.ValidateResponse(&op, 200, headers, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if len(findings) != 0 {
					t.Fatalf("valid response rejected: %+v", findings)
				}
				return
			}
			if len(findings) != 1 {
				t.Fatalf("findings = %+v, want one body violation at %q", findings, tc.pointer)
			}
			got := findings[0]
			if got.Kind != validation.BodyViolation || got.Reason != tc.reason || got.Pointer == nil || *got.Pointer != tc.pointer {
				t.Fatalf("finding = %+v, want %q at %q", got, tc.reason, tc.pointer)
			}
		})
	}
}

func TestResponsePortScopesWriteOnlyRequirementsAcrossDependentSchemas(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readConditionalRecord")
	headers := http.Header{"Content-Type": {"application/json"}}
	for _, tc := range []struct {
		name, body, reason, pointer string
	}{
		{name: "write-only property omitted", body: `{"variant":"a"}`},
		{name: "ordinary property present", body: `{"secret":"public"}`},
		{name: "ordinary property omitted", body: `{}`, reason: "A required property is missing."},
		{name: "write-only property present", body: `{"variant":"a","secret":"hidden"}`, reason: "The response contains a write-only property.", pointer: "/secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := service.ValidateResponse(&op, 201, headers, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" && len(findings) == 0 {
				return
			}
			if tc.reason != "" && len(findings) == 1 {
				got := findings[0]
				if got.Kind == validation.BodyViolation && got.Reason == tc.reason && got.Pointer != nil && *got.Pointer == tc.pointer {
					return
				}
			}
			t.Fatalf("findings = %+v, want %q at %q", findings, tc.reason, tc.pointer)
		})
	}
}

func TestResponsePortValidatesJSONSyntaxWithoutSchema(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readAsset")
	for _, tc := range []struct {
		name, media, body string
		invalid           bool
	}{
		{name: "valid scalar", media: "application/json", body: `true`},
		{name: "malformed scalar", media: "application/json", body: `tru`, invalid: true},
		{name: "multiple values", media: "application/json", body: `true null`, invalid: true},
		{name: "malformed vendor JSON", media: "application/vnd.specmoor.report+json", body: `{`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := http.Header{"Content-Type": {tc.media}}
			findings, err := service.ValidateResponse(&op, 201, headers, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if !tc.invalid && len(findings) != 0 {
				t.Fatalf("valid JSON rejected: %+v", findings)
			}
			if tc.invalid && (len(findings) != 1 || findings[0].Kind != validation.BodyViolation || findings[0].SpecFile != "contract.yaml") {
				t.Fatalf("findings = %+v, want a located body violation", findings)
			}
		})
	}
}

func TestResponsePortRequiresOneXMLDocument(t *testing.T) {
	service := responseService(t, "3.1.0", "")
	op, _ := service.Contract.ResolveOperation("readAsset")
	const document = `<root><title>Title</title></root>`
	for _, tc := range []struct {
		name, media, body string
		invalid           bool
	}{
		{name: "one document", media: "application/xml", body: document},
		{name: "document with declaration and trailing comment", media: "application/xml", body: "\ufeff" + `<?xml version="1.0"?>` + document + "\n<!-- done -->"},
		{name: "second root", media: "application/xml", body: document + `<second/>`, invalid: true},
		{name: "trailing text", media: "application/xml", body: document + `more`, invalid: true},
		{name: "leading text", media: "application/xml", body: `more` + document, invalid: true},
		{name: "valid document without schema", media: "text/xml", body: `<root/>`},
		{name: "malformed document without schema", media: "text/xml", body: `<root>`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := http.Header{"Content-Type": {tc.media}}
			findings, err := service.ValidateResponse(&op, 202, headers, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if !tc.invalid && len(findings) != 0 {
				t.Fatalf("valid XML rejected: %+v", findings)
			}
			if tc.invalid && (len(findings) != 1 || findings[0].Kind != validation.BodyViolation || findings[0].SpecFile != "contract.yaml") {
				t.Fatalf("findings = %+v, want a located body violation", findings)
			}
		})
	}
}

func TestResponsePortValidatesDeclaredXMLNames(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := responseService(t, version, "")
			op, _ := service.Contract.ResolveOperation("readAsset")
			headers := http.Header{"Content-Type": {"application/xml"}}
			for _, tc := range []struct {
				name, body, reason, pointer string
				status                      int
			}{
				{name: "required attribute", status: 203, body: `<root category-id="12"><title>Title</title></root>`},
				{name: "missing attribute", status: 203, body: `<root><title>Title</title></root>`, reason: "A required property is missing."},
				{name: "child with attribute property name", status: 203, body: `<root><title>Title</title><category>12</category></root>`, reason: "A required property is missing."},
				{name: "attribute below its minimum", status: 203, body: `<root category-id="1"><title>Title</title></root>`, reason: "The value does not satisfy the Contract.", pointer: "/category"},
				{name: "write-only attribute", status: 203, body: `<root category-id="12" secret="hidden"><title>Title</title></root>`, reason: "The response contains a write-only property.", pointer: "/secret"},
				{name: "empty object", status: 206, body: `<root/>`},
				{name: "composed write-only attribute", status: 206, body: `<root xmlns:a="urn:specmoor:asset" a:secret="hidden"/>`, reason: "The response contains a write-only property.", pointer: "/secret"},
				{name: "attribute in wrong namespace", status: 206, body: `<root secret="hidden"/>`},
				{name: "aliased elements", status: 207, body: `<root xmlns:a="urn:specmoor:asset"><a:asset-metadata><asset-title>Title</asset-title></a:asset-metadata></root>`},
				{name: "child with aliased property name", status: 207, body: `<root xmlns:a="urn:specmoor:asset"><a:metadata><asset-title>Title</asset-title></a:metadata></root>`, reason: "A required property is missing."},
				{name: "aliased element in wrong namespace", status: 207, body: `<root xmlns:a="urn:wrong"><a:asset-metadata><asset-title>Title</asset-title></a:asset-metadata></root>`, reason: "A required property is missing."},
				{name: "oneOf write-only attribute", status: 208, body: `<root secret="hidden"><variant>a</variant></root>`, reason: "The response contains a write-only property.", pointer: "/secret"},
				{name: "oneOf ordinary attribute", status: 208, body: `<root secret="public"><variant>b</variant></root>`},
				{name: "anyOf write-only attribute", status: 209, body: `<root secret="hidden"><variant>a</variant></root>`, reason: "The response contains a write-only property.", pointer: "/secret"},
				{name: "anyOf ordinary attribute", status: 209, body: `<root secret="public"><variant>b</variant></root>`},
				{name: "wrapped items", status: 210, body: `<root><items><item>one</item><item>two</item></items></root>`},
				{name: "empty wrapper", status: 210, body: `<root><items/></root>`},
				{name: "wrong wrapped item name", status: 210, body: `<root><items><other>one</other></items></root>`, reason: "The value has an invalid type.", pointer: "/items"},
				{name: "wrong wrapped item value", status: 210, body: `<root><items><item>other</item></items></root>`, reason: "The value is outside the choices allowed by the Contract.", pointer: "/items/0"},
				{name: "aliased wrapper with default item name", status: 210, body: `<root><items/><counts><counts>12</counts></counts></root>`},
				{name: "one unwrapped item", status: 211, body: `<root xmlns:a="urn:specmoor:asset"><a:item>one</a:item></root>`},
				{name: "multiple unwrapped items", status: 211, body: `<root xmlns:a="urn:specmoor:asset"><a:item>one</a:item><a:item>two</a:item></root>`},
				{name: "ignored unwrapped collection name", status: 211, body: `<root><ignored>one</ignored></root>`, reason: "A required property is missing."},
				{name: "wrong unwrapped item namespace", status: 211, body: `<root xmlns:a="urn:wrong"><a:item>one</a:item></root>`, reason: "A required property is missing."},
			} {
				t.Run(tc.name, func(t *testing.T) {
					findings, err := service.ValidateResponse(&op, tc.status, headers, []byte(tc.body))
					if err != nil {
						t.Fatal(err)
					}
					if tc.reason == "" && len(findings) == 0 {
						return
					}
					if tc.reason != "" && len(findings) == 1 {
						got := findings[0]
						if got.Kind == validation.BodyViolation && got.Reason == tc.reason && got.Pointer != nil && *got.Pointer == tc.pointer && got.SpecFile == "contract.yaml" {
							return
						}
					}
					t.Fatalf("findings = %+v, want %q at %q", findings, tc.reason, tc.pointer)
				})
			}
		})
	}
}
