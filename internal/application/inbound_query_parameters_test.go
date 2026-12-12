package application_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/validation"
)

func TestInboundScalarQuerySchemaAlternatives(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Query, version: '1'}
paths:
  /union:
    get:
      parameters:
        - name: value
          in: query
          required: true
          style: form
          explode: true
          schema: {type: [integer, string]}
      responses: {'200': {description: OK}}
  /composed:
    parameters:
      - {name: 'value[part]', in: query, required: true, schema: {type: integer}}
    get:
      parameters:
        - {$ref: '#/components/parameters/Color'}
      responses: {'200': {description: OK}}
  /exclusive:
    get:
      parameters:
        - name: value
          in: query
          schema:
            oneOf:
              - {type: integer, minimum: 1}
              - {type: integer, maximum: 3}
      responses: {'200': {description: OK}}
components:
  parameters:
    Color:
      name: 'value[part]'
      in: query
      schema:
        anyOf:
          - {type: string, enum: [red]}
          - {type: string, enum: [blue]}
`)
	for _, tt := range []struct {
		name, target, invalidParameter string
	}{
		{name: "string in type union", target: "/union?value=word"},
		{name: "integer in type union", target: "/union?value=7"},
		{name: "required is preserved", target: "/union", invalidParameter: "value"},
		{name: "literal form delimiter is rejected", target: "/union?value=word,word", invalidParameter: "value"},
		{name: "literal reserved character is rejected", target: "/union?value=word/word", invalidParameter: "value"},
		{name: "encoded reserved characters are values", target: "/union?value=word%2Cword%2Fword"},
		{name: "Operation overrides inherited required", target: "/composed"},
		{name: "first anyOf branch", target: "/composed?value%5Bpart%5D=red"},
		{name: "second anyOf branch", target: "/composed?value%5Bpart%5D=blue"},
		{name: "value outside anyOf", target: "/composed?value%5Bpart%5D=private-green", invalidParameter: "value[part]"},
		{name: "later occurrence outside anyOf", target: "/composed?value%5Bpart%5D=red&value%5Bpart%5D=private-green", invalidParameter: "value[part]"},
		{name: "value matching exactly one oneOf branch", target: "/exclusive?value=0"},
		{name: "value matching overlapping oneOf branches", target: "/exclusive?value=2", invalidParameter: "value"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, tt.target, nil), "")
			if tt.invalidParameter == "" {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("unexpected Contract Violations: %+v", result.Violations)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) == 0 {
				t.Fatalf("expected a query parameter Contract Violation, got %+v", result)
			}
			for _, finding := range result.Violations {
				if finding.Kind != validation.ParameterViolation || finding.ParameterName != tt.invalidParameter ||
					finding.ParameterLocation != "query" || finding.Pointer != nil || finding.SpecFile != "contract.yaml" ||
					finding.SpecLine < 1 || finding.SpecColumn < 1 {
					t.Errorf("unexpected query parameter diagnostic: %+v", finding)
				}
			}
			encoded, err := json.Marshal(result.Problem)
			if err != nil || strings.Contains(string(encoded), "private-green") {
				t.Errorf("unsafe Problem Details: %s (%v)", encoded, err)
			}
		})
	}
}
