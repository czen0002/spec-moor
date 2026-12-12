package application_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/validation"
)

func TestInboundQueryArraySchemas(t *testing.T) {
	service := inboundService(t, "", `openapi: 3.1.0
info: {title: Query arrays, version: '1'}
paths:
  /exploded:
    get:
      parameters:
        - name: levels
          in: query
          required: true
          schema: {type: array, minItems: 2, maxItems: 2, uniqueItems: true, items: {type: integer, minimum: 5}}
      responses: {'200': {description: OK}}
  /form:
    get:
      parameters:
        - name: levels
          in: query
          explode: false
          schema: {type: array, minItems: 2, maxItems: 2, items: {type: string, enum: ['a,b', c]}}
      responses: {'200': {description: OK}}
  /items:
    get:
      parameters:
        - name: levels
          in: query
          style: form
          explode: true
          schema: {type: array, items: {type: integer, minimum: 5}}
      responses: {'200': {description: OK}}
  /distinct:
    get:
      parameters:
        - name: levels
          in: query
          schema: {type: array, uniqueItems: true, items: {type: integer}}
      responses: {'200': {description: OK}}
  /pipe:
    get:
      parameters:
        - name: levels
          in: query
          style: pipeDelimited
          schema: {type: array, minItems: 2, items: {type: integer, minimum: 5}}
      responses: {'200': {description: OK}}
  /space:
    get:
      parameters:
        - name: levels
          in: query
          style: spaceDelimited
          schema: {type: array, minItems: 2, items: {type: integer, minimum: 5}}
      responses: {'200': {description: OK}}
`)
	for _, tc := range []struct {
		name, target string
		invalid      bool
	}{
		{name: "one array across repeated keys", target: "/exploded?levels=5&levels=6"},
		{name: "too few items", target: "/exploded?levels=5", invalid: true},
		{name: "too many items", target: "/exploded?levels=5&levels=6&levels=7", invalid: true},
		{name: "item below minimum", target: "/items?levels=4", invalid: true},
		{name: "duplicate numbers with different spellings", target: "/distinct?levels=5&levels=5.0", invalid: true},
		{name: "escaped comma in packed form", target: "/form?levels=a%2Cb,c"},
		{name: "literal comma in packed form", target: "/form?levels=a,b,c", invalid: true},
		{name: "encoded pipe delimiter", target: "/pipe?levels=5%7C6"},
		{name: "literal pipe delimiter", target: "/pipe?levels=5|6"},
		{name: "invalid pipe-delimited item", target: "/pipe?levels=4%7C6", invalid: true},
		{name: "encoded space delimiter", target: "/space?levels=5%206"},
		{name: "form-encoded space delimiter", target: "/space?levels=5+6"},
		{name: "invalid space-delimited item", target: "/space?levels=4%206", invalid: true},
		{name: "bracketed key cannot stand in for array", target: "/exploded?levels[x]=5&levels[x]=6", invalid: true},
		{name: "unrelated bracketed key beside array", target: "/exploded?levels=5&levels=6&levels[x]=private-value,99"},
		{name: "malformed item", target: "/items?levels=private-value", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			checkInboundArrayParameter(t, service.ValidateRequest(request, ""), "query", tc.invalid)
		})
	}
}

func TestInboundHeaderAndCookieArraySchemas(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Header and cookie arrays, version: '1'}
paths:
  /header:
    get:
      parameters:
        - name: levels
          in: header
          required: true
          schema: {type: array, minItems: 2, maxItems: 2, items: {type: integer, minimum: 5}}
      responses: {'200': {description: OK}}
  /cookie:
    get:
      parameters:
        - name: levels
          in: cookie
          required: true
          explode: false
          schema: {type: array, minItems: 2, maxItems: 2, items: {type: integer, minimum: 5}}
      responses: {'200': {description: OK}}
`, version))
			for _, tc := range []struct {
				location, name string
				values         []string
				invalid        bool
			}{
				{location: "header", name: "packed", values: []string{"5,6"}},
				{location: "header", name: "repeated field lines", values: []string{"5", "6"}},
				{location: "header", name: "below item minimum", values: []string{"4,6"}, invalid: true},
				{location: "header", name: "too few", values: []string{"5"}, invalid: true},
				{location: "header", name: "missing", invalid: true},
				{location: "cookie", name: "packed", values: []string{"5,6"}},
				{location: "cookie", name: "below item minimum", values: []string{"4,6"}, invalid: true},
				{location: "cookie", name: "too many", values: []string{"5,6,7"}, invalid: true},
				{location: "cookie", name: "missing", invalid: true},
			} {
				t.Run(tc.location+"/"+tc.name, func(t *testing.T) {
					t.Parallel()
					request := httptest.NewRequest(http.MethodGet, "/"+tc.location, nil)
					for _, value := range tc.values {
						if tc.location == "header" {
							request.Header.Add("levels", value)
						} else {
							request.AddCookie(&http.Cookie{Name: "levels", Value: value})
						}
					}
					checkInboundArrayParameter(t, service.ValidateRequest(request, ""), tc.location, tc.invalid)
				})
			}
		})
	}
}

func checkInboundArrayParameter(t *testing.T, result validation.InboundResult, location string, invalid bool) {
	t.Helper()
	if !invalid {
		if result.Problem != nil || len(result.Violations) != 0 {
			t.Fatalf("valid parameter rejected: %+v", result.Violations)
		}
		return
	}
	if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != 1 {
		t.Fatalf("expected one parameter Contract Violation, got %+v", result)
	}
	finding := result.Violations[0]
	if finding.Kind != validation.ParameterViolation || finding.ParameterName != "levels" ||
		finding.ParameterLocation != location || finding.Pointer != nil || finding.SpecFile != "contract.yaml" ||
		finding.SpecLine < 1 || finding.SpecColumn < 1 {
		t.Errorf("unexpected parameter diagnostic: %+v", finding)
	}
	report, err := json.Marshal(result.Problem)
	if err != nil || strings.Contains(string(report), "private-value") {
		t.Errorf("unsafe Problem Details: %s (%v)", report, err)
	}
}

func TestInboundCookieArrayExplodeDefaults(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Cookie arrays, version: '1'}
paths:
  /implicit:
    get:
      parameters:
        - {name: levels, in: cookie, required: true, schema: {type: array, minItems: 2, items: {type: integer}}}
      responses: {'200': {description: OK}}
  /exploded:
    get:
      parameters:
        - {name: levels, in: cookie, required: true, explode: true, schema: {type: array, minItems: 2, items: {type: integer}}}
      responses: {'200': {description: OK}}
  /packed:
    get:
      parameters:
        - {name: levels, in: cookie, required: true, explode: false, schema: {type: array, minItems: 2, items: {type: integer}}}
      responses: {'200': {description: OK}}
`, version))
			for _, tc := range []struct {
				path, cookie string
				invalid      bool
			}{
				{"/implicit", "levels=5; levels=6", false},
				{"/exploded", "levels=5; levels=6", false},
				{"/packed", "levels=5; levels=6", true},
				{"/implicit", `levels="5,6"`, true},
				{"/exploded", `levels="5,6"`, true},
				{"/packed", `levels="5,6"`, false},
			} {
				request := httptest.NewRequest(http.MethodGet, tc.path, nil)
				request.Header.Set("Cookie", tc.cookie)
				t.Run(tc.path+"/"+tc.cookie, func(t *testing.T) {
					checkInboundArrayParameter(t, service.ValidateRequest(request, ""), "cookie", tc.invalid)
				})
			}
		})
	}
}
