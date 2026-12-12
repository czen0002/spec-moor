package application_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/czen/specmoor/internal/validation"
)

func TestInboundMixedFormQueryParameter(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		for _, required := range []bool{true, false} {
			for _, allowReserved := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/required=%t/allowReserved=%t", version, required, allowReserved), func(t *testing.T) {
					service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Alternatives, version: '1'}
paths:
  /check:
    get:
      parameters:
        - name: filter
          in: query
          required: %t
          allowReserved: %t
          schema:
            oneOf:
              - type: string
                enum: [all, 'a/b']
              - type: object
                properties: {level: {type: integer}}
                required: [level]
                additionalProperties: false
      responses: {'200': {description: OK}}
`, version, required, allowReserved))
					for _, check := range []struct {
						name, query string
						invalid     bool
					}{
						{name: "valid named value", query: "filter=all"},
						{name: "invalid named value", query: "filter=other", invalid: true},
						{name: "valid object", query: "level=3"},
						{name: "invalid object", query: "level=other", invalid: true},
						{name: "absent", invalid: required},
						{name: "raw reserved character", query: "filter=a/b", invalid: !allowReserved},
						{name: "encoded reserved character", query: "filter=a%2Fb"},
					} {
						t.Run(check.name, func(t *testing.T) {
							result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, "/check?"+check.query, nil), "")
							if !check.invalid {
								if result.Problem != nil || len(result.Violations) != 0 {
									t.Fatalf("valid request rejected: %+v", result.Violations)
								}
								return
							}
							if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
								t.Fatalf("expected one parameter Contract Violation, got %+v", result)
							}
							finding := result.Violations[0]
							if finding.Kind != validation.ParameterViolation || finding.ParameterName != "filter" || finding.ParameterLocation != "query" {
								t.Errorf("unexpected parameter diagnostic: %+v", finding)
							}
						})
					}
				})
			}
		}
	}
}

func TestInboundMixedFormQueryParameterObjectMembers(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Form Query, version: '1'}
paths:
  /mixed:
    get:
      parameters:
        - name: filter
          in: query
          schema:
            oneOf:
              - {type: array, minItems: 2, items: {type: string, enum: [all, recent]}}
              - type: object
                patternProperties: {'^filter$': {type: integer}}
                properties: {level: {type: integer}}
      responses: {'200': {description: OK}}
  /open:
    get:
      parameters:
        - name: filter
          in: query
          schema:
            oneOf:
              - {type: string, enum: [all]}
              - {type: object, properties: {level: {type: integer}}}
      responses: {'200': {description: OK}}
  /object:
    get:
      parameters:
        - name: filter
          in: query
          schema:
            allOf:
              - {type: object, additionalProperties: {type: integer}}
      responses: {'200': {description: OK}}
`)
	for _, check := range []struct {
		name, target string
		invalid      bool
	}{
		{name: "exploded array alternative", target: "/mixed?filter=all&filter=recent"},
		{name: "named key matches object property pattern", target: "/mixed?filter=3"},
		{name: "invalid named array and object", target: "/mixed?filter=other", invalid: true},
		{name: "invalid exact value cannot become an extra object field", target: "/open?filter=other&level=3", invalid: true},
		{name: "sole object allows its parameter name as an additional property", target: "/object?filter=3"},
	} {
		t.Run(check.name, func(t *testing.T) {
			result := service.ValidateRequest(httptest.NewRequest(http.MethodGet, check.target, nil), "")
			if (result.Problem != nil) != check.invalid {
				t.Fatalf("expected violation=%t, got %+v", check.invalid, result)
			}
		})
	}
}
