package application_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
  /reserved:
    get:
      parameters:
        - {name: value, in: query, schema: {type: string}}
        - {name: unrestricted, in: query, allowReserved: true, schema: {type: string}}
      responses: {'200': {description: OK}}
  /objects:
    get:
      parameters:
        - name: value
          in: query
          schema: {type: integer}
        - name: filter
          in: query
          required: true
          style: deepObject
          explode: true
          schema:
            type: object
            properties: {level: {type: integer}}
            required: [level]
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
		{name: "bracketed key cannot stand in for required scalar", target: "/union?value[part]=7", invalidParameter: "value"},
		{name: "bracketed key alongside required scalar", target: "/union?value=7&value[part]=ignored,ignored"},
		{name: "literal form delimiter is rejected", target: "/union?value=word,word", invalidParameter: "value"},
		{name: "literal reserved character is rejected", target: "/union?value=word/word", invalidParameter: "value"},
		{name: "encoded reserved characters are values", target: "/union?value=word%2Cword%2Fword"},
		{name: "default form rejects raw reserved characters", target: "/reserved?value=word/word", invalidParameter: "value"},
		{name: "default form accepts encoded reserved characters", target: "/reserved?value=word%2Fword"},
		{name: "allowReserved permits raw reserved characters", target: "/reserved?unrestricted=word/word"},
		{name: "Operation overrides inherited required", target: "/composed"},
		{name: "first anyOf branch", target: "/composed?value%5Bpart%5D=red"},
		{name: "second anyOf branch", target: "/composed?value%5Bpart%5D=blue"},
		{name: "value outside anyOf", target: "/composed?value%5Bpart%5D=private-green", invalidParameter: "value[part]"},
		{name: "later occurrence outside anyOf", target: "/composed?value%5Bpart%5D=red&value%5Bpart%5D=private-green", invalidParameter: "value[part]"},
		{name: "value matching exactly one oneOf branch", target: "/exclusive?value=0"},
		{name: "value matching overlapping oneOf branches", target: "/exclusive?value=2", invalidParameter: "value"},
		{name: "deepObject beside an undeclared bracketed key", target: "/objects?filter[level]=5&value[part]=ignored"},
		{name: "invalid deepObject member", target: "/objects?filter[level]=invalid", invalidParameter: "filter"},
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

func TestInboundNamedScalarParameterSchemas(t *testing.T) {
	for _, tc := range []struct {
		version, location, name, schema, valid, invalid string
	}{
		{"3.0.3", "query", "boolean enum", "{type: boolean, enum: [true]}", "true", "false"},
		{"3.0.3", "header", "boolean enum", "{type: boolean, enum: [true]}", "true", "false"},
		{"3.0.3", "cookie", "boolean enum", "{type: boolean, enum: [true]}", "true", "false"},
		{"3.1.0", "query", "boolean enum", "{type: boolean, enum: [true]}", "true", "false"},
		{"3.1.0", "header", "boolean enum", "{type: boolean, enum: [true]}", "true", "false"},
		{"3.1.0", "cookie", "boolean enum", "{type: boolean, enum: [true]}", "true", "false"},
		{"3.1.0", "query", "untyped const", "{const: allowed}", "allowed", "private-value"},
		{"3.1.0", "header", "composed alternatives", "{anyOf: [{type: integer, minimum: 4}, {type: string, enum: [allowed]}]}", "42", "private-value"},
		{"3.1.0", "cookie", "composed alternatives", "{anyOf: [{type: integer, minimum: 4}, {type: string, enum: [allowed]}]}", "42", "private-value"},
	} {
		t.Run(tc.version+"/"+tc.location+"/"+tc.name, func(t *testing.T) {
			service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Parameters, version: '1'}
paths:
  /feature:
    get:
      parameters:
        - name: enabled
          in: %s
          required: true
          schema: %s
      responses: {'200': {description: OK}}
`, tc.version, tc.location, tc.schema))
			for _, check := range []struct {
				name, value string
				wantError   bool
			}{
				{"valid", tc.valid, false},
				{"invalid", tc.invalid, true},
				{"missing required", "", true},
			} {
				t.Run(check.name, func(t *testing.T) {
					t.Parallel()
					request := httptest.NewRequest(http.MethodGet, "/feature", nil)
					if check.value != "" {
						switch tc.location {
						case "query":
							request.URL.RawQuery = "enabled=" + url.QueryEscape(check.value)
						case "header":
							request.Header.Set("enabled", check.value)
						case "cookie":
							request.AddCookie(&http.Cookie{Name: "enabled", Value: check.value})
						}
					}
					result := service.ValidateRequest(request, "")
					if !check.wantError {
						if result.Problem != nil || len(result.Violations) != 0 {
							t.Fatalf("valid parameter rejected: %+v", result.Violations)
						}
						return
					}
					if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
						t.Fatalf("expected one parameter Contract Violation, got %+v", result)
					}
					finding := result.Violations[0]
					if finding.Kind != validation.ParameterViolation || finding.ParameterName != "enabled" ||
						finding.ParameterLocation != tc.location || finding.Pointer != nil || finding.SpecFile != "contract.yaml" ||
						finding.SpecLine < 1 || finding.SpecColumn < 1 {
						t.Errorf("unexpected parameter diagnostic: %+v", finding)
					}
					report, err := json.Marshal(result.Problem)
					if err != nil || strings.Contains(string(report), "private-value") {
						t.Errorf("unsafe Problem Details: %s (%v)", report, err)
					}
				})
			}
		})
	}
}

func TestInboundExplodedQueryObjects(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Query objects, version: '1'}
paths:
  /options:
    get:
      parameters:
        - name: filter
          in: query
          schema:
            type: object
            allOf:
              - properties:
                  level: {type: integer}
                  postal: {type: string, pattern: '^[0-9]{5}$'}
                  tag: {type: string, enum: ['a/b', 'a b', 'a+b']}
                required: [level]
                additionalProperties: false
        - {name: term, in: query, required: true, schema: {type: string}}
      responses: {'200': {description: OK}}
  /required:
    get:
      parameters:
        - name: filter
          in: query
          required: true
          allowReserved: true
          schema:
            allOf:
              - type: object
                properties:
                  level: {type: integer}
                  tag: {type: string, enum: ['a/b']}
                required: [level]
        - {name: term, in: query, required: true, schema: {type: string}}
      responses: {'200': {description: OK}}
  /separate:
    get:
      parameters:
        - name: filter
          in: query
          schema:
            type: object
            properties: {level: {type: integer}}
            required: [level]
            additionalProperties: false
        - name: sort
          in: query
          schema:
            type: object
            properties: {order: {type: string, enum: [asc, desc]}}
            patternProperties: {'^label-': {type: string, enum: ['00123']}}
            required: [order]
            additionalProperties: false
        - name: paging
          in: query
          style: deepObject
          explode: true
          schema:
            type: object
            properties: {page: {type: integer}}
      responses: {'200': {description: OK}}
`)
	for _, tc := range []struct {
		name, target, invalid string
	}{
		{name: "required scalar checked after optional object", target: "/options?level=5", invalid: "term"},
		{name: "required scalar does not require optional object", target: "/options?term=valid"},
		{name: "declared scalar stays outside closed object", target: "/options?level=5&term=valid"},
		{name: "object property in allOf retains its string type", target: "/options?level=5&postal=00123&term=valid"},
		{name: "object property in allOf must match its pattern", target: "/options?level=5&postal=private-value&term=valid", invalid: "filter"},
		{name: "raw reserved character in object value", target: "/options?level=5&tag=a/b&term=valid", invalid: "filter"},
		{name: "encoded reserved character in object value", target: "/options?level=5&tag=a%2Fb&term=valid"},
		{name: "plus represents space in object value", target: "/options?level=5&tag=a+b&term=valid"},
		{name: "encoded plus in object value", target: "/options?level=5&tag=a%2Bb&term=valid"},
		{name: "invalid object member", target: "/options?level=private-value&term=valid", invalid: "filter"},
		{name: "extra member violates closed object", target: "/options?level=5&term=valid&extra=private-value", invalid: "filter"},
		{name: "required object needs a member", target: "/required?term=valid", invalid: "filter"},
		{name: "required object type declared in allOf", target: "/required?level=5&term=valid"},
		{name: "required object in allOf validates its properties", target: "/required?level=private-value&term=valid", invalid: "filter"},
		{name: "allowReserved permits raw reserved character in object value", target: "/required?level=5&tag=a/b&term=valid"},
		{name: "each exploded object sees its own members", target: "/separate?level=5&order=asc&paging[page]=1"},
		{name: "matching pattern attributes a property to its object", target: "/separate?level=5&order=asc&label-id=00123"},
		{name: "pattern property is validated alongside another object", target: "/separate?level=5&order=asc&label-id=private-value", invalid: "sort"},
		{name: "valid first object does not bypass later invalid object", target: "/separate?level=5&order=private-value", invalid: "sort"},
		{name: "absent first object does not bypass later deepObject", target: "/separate?paging[page]=private-value", invalid: "paging"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			result := service.ValidateRequest(request, "")
			if tc.invalid == "" {
				if result.Problem != nil || len(result.Violations) != 0 {
					t.Fatalf("valid request rejected: %+v", result.Violations)
				}
				return
			}
			if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
				t.Fatalf("expected one parameter Contract Violation for %q, got %+v", tc.invalid, result)
			}
			finding := result.Violations[0]
			if finding.Kind != validation.ParameterViolation || finding.ParameterName != tc.invalid || finding.ParameterLocation != "query" ||
				finding.Pointer != nil || finding.SpecFile != "contract.yaml" || finding.SpecLine < 1 || finding.SpecColumn < 1 {
				t.Errorf("unexpected parameter diagnostic: %+v", finding)
			}
		})
	}
}
