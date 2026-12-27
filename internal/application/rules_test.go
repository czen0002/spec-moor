package application_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/validation"
)

const ruleContract = `openapi: 3.1.0
info: {title: Members, version: '1'}
paths:
  /members:
    post:
      operationId: createMember
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [name]
              properties:
                name: {type: string}
      responses:
        '200':
          description: Member
          content:
            application/json:
              schema:
                type: object
                required: [name]
                properties:
                  name: {type: string}
        '204': {description: Empty}
`

func TestEvaluateRuleEnforcesInboundBeforeSelectingRule(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: echo
    enabled: true
    operationId: createMember
    validationMode: disabled
    match: {body: [{path: '$.name', exists: true}]}
    response:
      status: 200
      template: '{{toJson .Request.Body}}'
`)
	for _, test := range []struct {
		name, body, accept string
		mode               config.ValidationMode
		wantStatus         int
		wantProblem        string
		wantBody           string
	}{
		{"schema violation", `{"name":false}`, "application/json", "", 400, "request-contract-violation", ""},
		{"malformed request", `{"name":`, "application/json", "", 400, "request-contract-violation", ""},
		{"strict Accept", `{"name":"Ada"}`, "text/plain", "", 406, "not-acceptable", ""},
		{"warning Accept", `{"name":"Ada"}`, "text/plain", config.Warning, 200, "", `{"name":"Ada"}`},
		{"valid request", `{"name":"Ada"}`, "application/json", "", 200, "", `{"name":"Ada"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/members", nil)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", test.accept)
			result := service.EvaluateRule(request, []byte(test.body), test.mode)
			if result.Err != nil || result.Status != test.wantStatus || string(result.Body) != test.wantBody {
				t.Fatalf("result = %+v, body = %s", result, result.Body)
			}
			if test.wantProblem != "" {
				if result.Problem == nil || result.Problem.Type != "https://specmoor.dev/problems/"+test.wantProblem ||
					result.Headers.Get("Content-Type") != validation.ProblemMediaType || result.OutboundMode != "" {
					t.Fatalf("rejection = %+v", result)
				}
				if test.wantStatus == http.StatusBadRequest && result.RuleID != "" {
					t.Fatalf("inbound rejection selected a Rule: %+v", result)
				}
			} else if result.Problem != nil || result.RuleID != "echo" ||
				result.Headers.Get("Content-Type") != "application/json" || result.OutboundMode != config.Disabled {
				t.Fatalf("Rule response = %+v", result)
			}
			if test.mode == config.Warning && (len(result.Violations) != 1 ||
				result.Violations[0].Kind != validation.AcceptViolation) {
				t.Fatalf("warning Accept did not produce an inbound finding: %+v", result.Violations)
			}
		})
	}
}

func TestEvaluateRuleAppliesOutboundPolicyToRenderedBytes(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: warning
    enabled: true
    operationId: createMember
    validationMode: warning
    match: {query: {allow: {exists: true}}}
    response:
      status: 200
      body: {name: 4}
  - id: strict
    enabled: true
    operationId: createMember
    validationMode: strict
    response:
      status: 200
      body: {name: 4}
`)
	for _, target := range []string{"/members", "/members?allow"} {
		request := httptest.NewRequest(http.MethodPost, target, nil)
		request.Header.Set("Content-Type", "application/json")
		result := service.EvaluateRule(request, []byte(`{"name":"Ada"}`), config.Disabled)
		if result.Err != nil || result.InboundMode != config.Disabled || len(result.Violations) != 1 ||
			result.Violations[0].Direction != validation.OutboundDirection {
			t.Fatalf("result = %+v", result)
		}
		if strings.Contains(target, "?") {
			if result.Status != 200 || result.Problem != nil || result.RuleID != "warning" ||
				result.OutboundMode != config.Warning || string(result.Body) != `{"name":4}` {
				t.Fatalf("warning response = %+v, body = %s", result, result.Body)
			}
		} else if result.Status != 500 || result.RuleID != "strict" || result.OutboundMode != config.Strict ||
			result.Problem == nil || result.Problem.Type != "https://specmoor.dev/problems/response-contract-violation" ||
			result.Headers.Get("X-SpecMoor-Error") != "response-contract-violation" || len(result.Body) != 0 {
			t.Fatalf("strict rejection = %+v", result)
		}
	}
}

func TestEvaluateRuleKeepsTemplateFailureProblemSafe(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: broken
    enabled: true
    operationId: createMember
    validationMode: disabled
    response:
      status: 200
      headers: {X-Template: configured-private-value}
      template: '{{.Request.Body.name}}{{jsonEscape .Request.Body}}'
`)
	request := httptest.NewRequest(http.MethodPost, "/members?apiKey=query-private-value", nil)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer bearer-private-value")
	got := service.EvaluateRule(request, []byte(`{"name":"body-private-value"}`), "")
	if got.Err != nil || got.Status != 500 || got.Problem == nil ||
		got.Problem.Type != "https://specmoor.dev/problems/template-render-failed" ||
		got.Problem.OperationAnchor != "createMember" || got.Headers.Get("Content-Type") != validation.ProblemMediaType ||
		len(got.Headers) != 1 || len(got.Body) != 0 {
		t.Fatalf("template rejection = %+v", got)
	}
	problem, err := json.Marshal(got.Problem)
	if err != nil || strings.Contains(string(problem), "private-value") {
		t.Fatalf("template Problem Details = %s, %v", problem, err)
	}
}

func TestEvaluateRuleDistinguishesAnEmptyResponseFromNoMatch(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: empty
    enabled: true
    operationId: createMember
    match: {query: {empty: {exists: true}}}
    response: {status: 204, headers: {Content-Type: application/json, X-Source: empty}}
`)
	for _, test := range []struct {
		method, target string
		status         int
		id, allow      string
	}{
		{http.MethodPost, "/members?empty", 204, "empty", ""},
		{http.MethodPost, "/members", 0, "", ""},
		{http.MethodGet, "/members", 405, "", "POST"},
		{http.MethodPost, "/unknown", 404, "", ""},
	} {
		request := httptest.NewRequest(test.method, test.target, nil)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json;q=0")
		got := service.EvaluateRule(request, []byte(`{"name":"Ada"}`), "")
		if got.Err != nil || got.Status != test.status || got.RuleID != test.id || len(got.Body) != 0 ||
			got.Headers.Get("Allow") != test.allow {
			t.Fatalf("%s %s result = %+v", test.method, test.target, got)
		}
		if test.status == 204 && (got.Problem != nil || got.Headers.Get("Content-Type") != "" ||
			got.Headers.Get("X-Source") != "empty") {
			t.Fatalf("bodyless response = %+v", got)
		}
	}
}

func loadRuleService(t *testing.T, rules string) *application.Service {
	t.Helper()
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", ruleContract, rules)
	return loadPreparedRuleService(t, root)
}

func loadPreparedRuleService(t *testing.T, root string) *application.Service {
	t.Helper()
	service, err := application.LoadService(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	return service
}

func writeRuleService(t *testing.T, settings, contract, rules string) string {
	t.Helper()
	root := t.TempDir()
	directory := filepath.Join(root, ".specmoor")
	writeService(t, directory, settings)
	if err := os.WriteFile(filepath.Join(root, "contract.yaml"), []byte(contract), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(directory, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "rules", "members.yaml"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}
