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

func TestInboundNamedParameterContent(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			service := inboundService(t, "", fmt.Sprintf(`openapi: %s
info: {title: Media-typed parameters, version: '1'}
paths:
  /check:
    get:
      parameters:
        - name: term
          in: query
          required: true
          content:
            application/json:
              schema: {type: string, enum: ['allowed+%%value']}
        - name: X-Filter
          in: header
          required: true
          content:
            application/json:
              schema: {type: object, properties: {level: {type: integer}}, required: [level]}
        - name: filter
          in: cookie
          required: true
          content:
            application/json:
              schema: {type: integer, minimum: 5}
      responses: {'200': {description: OK}}
`, version))
			const query = "term=%22allowed%2B%25value%22"
			for _, tc := range []struct {
				name, query, header, cookie string
				invalid                     map[string]string
			}{
				{name: "valid decoded JSON", query: query, header: `{"level":5}`, cookie: "filter=5"},
				{name: "required declarations", invalid: map[string]string{"term": "query", "X-Filter": "header", "filter": "cookie"}},
				{name: "exact query name is required", query: "term[part]=%22allowed%2B%25value%22", header: `{"level":5}`, cookie: "filter=5", invalid: map[string]string{"term": "query"}},
				{name: "malformed JSON", query: "term=allowed%2B%25value", header: "private-value", cookie: "filter=private-value", invalid: map[string]string{"term": "query", "X-Filter": "header", "filter": "cookie"}},
				{name: "JSON outside the schema", query: "term=%22private-value%22", header: `{"level":"private-value"}`, cookie: "filter=1", invalid: map[string]string{"term": "query", "X-Filter": "header", "filter": "cookie"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					request := httptest.NewRequest(http.MethodGet, "/check", nil)
					request.URL.RawQuery = tc.query
					if tc.header != "" {
						request.Header.Set("X-Filter", tc.header)
					}
					if tc.cookie != "" {
						request.Header.Set("Cookie", tc.cookie)
					}
					result := service.ValidateRequest(request, "")
					if len(tc.invalid) == 0 {
						if result.Problem != nil || len(result.Violations) != 0 {
							t.Fatalf("valid request rejected: %+v", result.Violations)
						}
						return
					}
					if result.Problem == nil || result.Problem.Status != http.StatusBadRequest || len(result.Violations) != len(tc.invalid) {
						t.Fatalf("expected parameter Contract Violations for %v, got %+v", tc.invalid, result)
					}
					found := make(map[string]bool)
					for _, item := range result.Violations {
						if item.Kind != validation.ParameterViolation || item.Pointer != nil || found[item.ParameterName] ||
							tc.invalid[item.ParameterName] != item.ParameterLocation || item.SpecFile != "contract.yaml" ||
							item.SpecLine < 1 || item.SpecColumn < 1 {
							t.Errorf("unexpected parameter diagnostic: %+v", item)
						}
						found[item.ParameterName] = true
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
