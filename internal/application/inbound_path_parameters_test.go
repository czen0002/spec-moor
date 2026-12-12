package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/validation"
)

func TestInboundPathParameterSerialization(t *testing.T) {
	const definition = `openapi: VERSION
info: {title: Items, version: '1'}
paths:
  /label/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, style: label, schema: {type: integer, minimum: 7}}
      responses: {'200': {description: OK}}
  /matrix/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, style: matrix, schema: {type: integer}}
      responses: {'200': {description: OK}}
  /enum/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {enum: [allowed]}}
      responses: {'200': {description: OK}}
  /all-of/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            allOf: [{type: integer}, {minimum: 7}]
      responses: {'200': {description: OK}}
  /one-of/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            oneOf: [{type: integer, minimum: 7}, {type: string, enum: [allowed]}]
      responses: {'200': {description: OK}}
  /composed-array/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            allOf:
              - {type: array, items: {allOf: [{type: integer}, {minimum: 7}]}}
              - {minItems: 2}
      responses: {'200': {description: OK}}
  /alternative-items/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            items:
              oneOf:
                - {type: string, enum: [latest]}
                - {type: integer, minimum: 5}
      responses: {'200': {description: OK}}
  /alternative-object/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            oneOf:
              - type: object
                required: [tag]
                properties:
                  tag: {type: string, enum: [latest]}
              - type: object
                required: [tag]
                properties:
                  tag: {type: integer, minimum: 5}
      responses: {'200': {description: OK}}
  /array/member-{id}.json:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            minItems: 2
            items: {type: string, enum: [allowed, 'a,b', 'a/b', '%2F']}
      responses: {'200': {description: OK}}
  /labels/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          style: label
          explode: true
          schema: {type: array, minItems: 2, items: {type: integer}}
      responses: {'200': {description: OK}}
  /matrix-array/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          style: matrix
          explode: true
          schema: {type: array, minItems: 2, items: {type: string, enum: ['a;b', 'c=d']}}
      responses: {'200': {description: OK}}
  /matrix-object/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          style: matrix
          explode: true
          schema:
            type: object
            required: [count, name]
            additionalProperties: false
            properties:
              count: {type: integer}
              name: {type: string, enum: ['a;b=c']}
      responses: {'200': {description: OK}}
  /content/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          content:
            application/json:
              schema:
                type: object
                required: [name]
                properties:
                  name: {type: string, enum: ['a/b']}
      responses: {'200': {description: OK}}
`
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := inboundService(t, "", strings.Replace(definition, "VERSION", version, 1))
			for _, tt := range []struct {
				target string
				valid  bool
			}{
				{"/label/.7", true},
				{"/label/7", false},
				{"/label/.6", false},
				{"/matrix/;id=7", true},
				{"/matrix/7", false},
				{"/matrix/;other=7", false},
				{"/enum/allowed", true},
				{"/enum/private-value", false},
				{"/all-of/7", true},
				{"/all-of/6", false},
				{"/one-of/7", true},
				{"/one-of/allowed", true},
				{"/one-of/6", false},
				{"/composed-array/7,8", true},
				{"/composed-array/7,6", false},
				{"/composed-array/7", false},
				{"/alternative-items/latest", true},
				{"/alternative-items/7", true},
				{"/alternative-items/latest,7", true},
				{"/alternative-items/latest,4", false},
				{"/alternative-object/tag,latest", true},
				{"/alternative-object/tag,7", true},
				{"/alternative-object/tag,4", false},
				{"/array/m%65mber-a%2Cb,a%2Fb,%252F.json", true},
				{"/array/member-allowed.json", false},
				{"/array/member-allowed,private-value.json", false},
				{"/labels/.1.2", true},
				{"/labels/.1,2", false},
				{"/matrix-array/;id=a%3Bb;id=c%3Dd", true},
				{"/matrix-array/;id=a%3Bb;other=c%3Dd", false},
				{"/matrix-object/;count=7;name=a%3Bb%3Dc", true},
				{"/matrix-object/;count=7;name=private-value", false},
				{"/content/%7B%22name%22%3A%22a%2Fb%22%7D", true},
				{"/content/%7B%22name%22%3A%22private-value%22%7D", false},
				{"/content/%7B%22name%22%3A", false},
			} {
				t.Run(tt.target, func(t *testing.T) {
					result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, tt.target, nil), "")
					if tt.valid {
						if result.Problem != nil || len(result.Violations) != 0 {
							t.Fatalf("unexpected Problem %+v", result.Problem)
						}
						return
					}
					if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
						t.Fatalf("Problem = %+v, violations = %+v", result.Problem, result.Violations)
					}
					violation := result.Violations[0]
					if violation.Kind != validation.ParameterViolation || violation.ParameterName != "id" ||
						violation.ParameterLocation != "path" || violation.SpecFile != "contract.yaml" ||
						violation.SpecLine <= 0 || violation.SpecColumn <= 0 {
						t.Fatalf("unexpected violation %+v", violation)
					}
					report, err := json.Marshal(result.Problem)
					if err != nil || strings.Contains(string(report), "private-value") {
						t.Fatalf("unsafe Problem %s, error %v", report, err)
					}
				})
			}
		})
	}
}

func TestInboundPathCollectionInterpretation(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            items: {type: [string, integer]}
            const: ['7']
      responses: {'200': {description: OK}}
  /fields/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            allOf:
              - type: object
                additionalProperties: {type: [integer, string]}
              - anyOf:
                  - {enum: [{name: '7', count: 8}, {name: '9', count: 10}]}
                  - {required: [alternate]}
      responses: {'200': {description: OK}}
  /search/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            items: {type: [integer, string]}
            contains: {const: '7'}
      responses: {'200': {description: OK}}
  /contains-integer/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: {type: array, contains: {type: integer}}
      responses: {'200': {description: OK}}
  /bounded-array/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: {type: array, maxItems: 2}
      responses: {'200': {description: OK}}
  /unique-items/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            allOf: [{uniqueItems: true}]
            contains: {type: integer}
      responses: {'200': {description: OK}}
  /unique-numbers/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: {type: array, uniqueItems: true, items: {type: number}}
      responses: {'200': {description: OK}}
  /unique-contains/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            allOf: [{uniqueItems: true}]
            contains: {type: integer}
            minContains: 13
      responses: {'200': {description: OK}}
  /distinct-bounded-contains/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            allOf:
              - {type: array, uniqueItems: true}
              - {contains: {type: integer, minimum: 30, exclusiveMaximum: 40}}
      responses: {'200': {description: OK}}
  /all-strings/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            items: {type: [integer, string]}
            contains: {type: string}
            minContains: 8
      responses: {'200': {description: OK}}
  /no-integers/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            items: {type: [integer, string]}
            not: {contains: {type: integer}}
      responses: {'200': {description: OK}}
`)
	sequence := "1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24"
	for _, tt := range []struct {
		target string
		valid  bool
	}{
		{"/items/7", true},
		{"/items/8", false},
		{"/fields/name,7,count,8", true},
		{"/fields/name,9,count,10", true},
		{"/fields/alternate,12", true},
		{"/fields/name,7,count,10", false},
		{"/search/7,8", true},
		{"/search/6,8", false},
		{"/contains-integer/7,blue", true},
		{"/contains-integer/7,8", true},
		{"/contains-integer/blue,2.5", false},
		{"/bounded-array/7,8", true},
		{"/bounded-array/" + strings.Repeat("7,", 32) + "7", false},
		{"/unique-items/7,8", true},
		{"/unique-items/7,7", true},
		{"/unique-items/10,10,11,11,12,12,13,13,14,14,15,15,16,16,17,17,18,18,19,19," +
			"20,20,21,21,22,22,23,23,24,24,25,25,26,26,27,27,28,28,29,29,30,30,31,31", true},
		{"/unique-items/" + strings.Repeat("7,", 24) + "7", false},
		{"/unique-items/7,7,7,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31", false},
		{"/unique-items/9007199254740993,9007199254740993.0,9007199254740993.0", true},
		{"/unique-items/9007199254740993,9007199254740993,9007199254740993.0,9007199254740993.0", false},
		{"/unique-numbers/7,7.0", false},
		{"/unique-numbers/9007199254740992,9007199254740993", true},
		{"/unique-numbers/9007199254740992,9007199254740993.0", true},
		{"/unique-numbers/9007199254740993,9007199254740993.0", false},
		{"/unique-numbers/9007199254740992.1,9007199254740992.2", true},
		{"/unique-numbers/9007199254740992.10,9007199254740992.1", false},
		{"/unique-contains/10,11,12,13,14,15,16,17,18,19,20,21,22", true},
		{"/unique-contains/10,10,11,11,12,12,13,13,14,14,15,15,16,16,17,17,18,18,19,19,20,20,21,21", false},
		{"/unique-contains/10,10,11,11,12,12,13,13,14,14,15,15,16,16,17,17,18,18,19,19,20,20,21,21,22", true},
		{"/distinct-bounded-contains/30," + sequence, true},
		{"/distinct-bounded-contains/" + sequence, false},
		{"/distinct-bounded-contains/40," + sequence, false},
		{"/all-strings/7,7,7,7,7,7,7,7", true},
		{"/all-strings/7,7,7,7,7,7,7", false},
		{"/no-integers/7,7,7,7,7,7,7,7", true},
	} {
		t.Run(tt.target, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			result := service.ValidateRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, tt.target, nil), "")
			if result.Err != nil {
				t.Fatalf("request validation failed: %v", result.Err)
			}
			if tt.valid {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("unexpected Problem %+v", result.Problem)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 ||
				result.Violations[0].Kind != validation.ParameterViolation || result.Violations[0].ParameterLocation != "path" {
				t.Fatalf("Problem = %+v, violations = %+v", result.Problem, result.Violations)
			}
		})
	}
}

func TestInboundPathParametersPreserveExactNumbers(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /number/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: number, minimum: 0}}
      responses: {'200': {description: OK}}
  /integer/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: integer}}
      responses: {'200': {description: OK}}
  /distinct/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: array, uniqueItems: true, items: {type: number}}}
      responses: {'200': {description: OK}}
`)
	for _, tt := range []struct {
		target string
		status int
	}{
		{"/number/-1e-400", http.StatusBadRequest},
		{"/number/1e-400", 0},
		{"/number/1e400", 0},
		{"/number/1e1000001", http.StatusBadRequest},
		{"/number/1e-1000001", http.StatusBadRequest},
		{"/number/0x10", http.StatusBadRequest},
		{"/number/1_000", http.StatusBadRequest},
		{"/number/1%2F2", http.StatusBadRequest},
		{"/integer/1e-400", http.StatusBadRequest},
		{"/integer/9223372036854775808", 0},
		{"/integer/9223372036854775808.0", 0},
		{"/distinct/1e-400,0", 0},
		{"/distinct/1e-400,10e-401", http.StatusBadRequest},
		{"/distinct/9223372036854775808,9223372036854775808.0", http.StatusBadRequest},
	} {
		t.Run(tt.target, func(t *testing.T) {
			result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, tt.target, nil), "")
			status := 0
			if result.Problem != nil {
				status = result.Problem.Status
			}
			if status != tt.status || result.Err != nil {
				t.Fatalf("status = %d, error = %v, want status %d", status, result.Err, tt.status)
			}
		})
	}
}

func TestInboundPathArrayWithLateSchemaAlternative(t *testing.T) {
	var alternatives strings.Builder
	for i := range 129 {
		fmt.Fprintf(&alternatives, "              - {const: [item%d]}\n", i)
	}
	alternatives.WriteString("              - {items: {type: integer}}\n")
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: array
            anyOf:
`+alternatives.String()+`      responses: {'200': {description: OK}}
`)

	result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, "/items/7", nil), "")
	if result.Problem != nil || len(result.Violations) != 0 {
		t.Fatalf("Problem = %+v, violations = %+v", result.Problem, result.Violations)
	}
}

func TestInboundPathParameterWithoutExplicitType(t *testing.T) {
	for _, tt := range []struct {
		name, schema, valid, invalid string
	}{
		{"number const", "{const: 7}", "7", "8"},
		{"array const", "{const: ['7']}", "7", "8"},
		{"object enum", "{enum: [{enabled: true, count: 7}]}", "enabled,true,count,7", "enabled,false,count,7"},
		{"large integer enum", "{enum: [9007199254740993]}", "9007199254740993", "9007199254740992"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: `+tt.schema+`
      responses: {'200': {description: OK}}
`)
			result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, "/items/"+tt.valid, nil), "")
			if result.Problem != nil || len(result.Violations) != 0 {
				t.Fatalf("valid request got Problem %+v and violations %+v", result.Problem, result.Violations)
			}
			result = service.ValidateRequest(httptest.NewRequest(http.MethodGet, "/items/"+tt.invalid, nil), "")
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("invalid request got Problem %+v and violations %+v", result.Problem, result.Violations)
			}
		})
	}
}

func TestInboundRequestCancellation(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: integer}}
      responses: {'200': {description: OK}}
`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	result := service.ValidateRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/items/private-value", nil), "")
	if !errors.Is(result.Err, context.Canceled) || result.Problem != nil || len(result.Violations) != 0 {
		t.Fatalf("error = %v, Problem = %+v, violations = %+v", result.Err, result.Problem, result.Violations)
	}
}

func TestInboundExternalPathParameterCoordinates(t *testing.T) {
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), "version: 1\ncontract: ../contract.yaml\n")
	for name, data := range map[string]string{
		"contract.yaml": `openapi: 3.1.0
info: {title: Items, version: '1'}
paths:
  /items/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema: {$ref: 'schemas.yaml#/Identifier'}
      responses: {'200': {description: OK}}
`,
		"schemas.yaml": "Identifier:\n  type: integer\n  minimum: 7\n",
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
	result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, "/items/6", nil), "")
	if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
		t.Fatalf("Problem = %+v, violations = %+v", result.Problem, result.Violations)
	}
	if got := result.Violations[0]; got.SpecFile != "schemas.yaml" || got.SpecLine <= 0 || got.SpecColumn <= 0 {
		t.Fatalf("violation did not identify the external schema: %+v", got)
	}
}
