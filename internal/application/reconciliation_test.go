package application_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
)

func TestReconcileReportsTheSameStaticBodyViolationAsRuntime(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: invalid-member
    enabled: true
    operationId: createMember
    response:
      status: 200
      body: {name: 42}
`)
	report, err := service.Reconcile(nil, "")
	if err != nil || report.Passed() || report.ConflictCount != 1 || len(report.Violations) != 1 {
		t.Fatalf("Reconciliation = %+v, %v", report, err)
	}

	request := httptest.NewRequest(http.MethodPost, "/members", nil)
	request.Header.Set("Content-Type", "application/json")
	live := service.EvaluateRule(request, []byte(`{"name":"Ada"}`), config.Strict)
	if live.Err != nil || live.Status != http.StatusInternalServerError || len(live.Violations) != 1 {
		t.Fatalf("runtime result = %+v", live)
	}
	got, want := report.Violations[0], live.Violations[0]
	if got.RuleID != "invalid-member" || got.OperationAnchor != "createMember" ||
		got.Code != string(want.Kind) || got.Severity != "conflict" || got.Reason != want.Reason ||
		got.Pointer == nil || want.Pointer == nil || *got.Pointer != "/name" || *got.Pointer != *want.Pointer ||
		got.SpecFile != want.SpecFile || got.SpecLine != want.SpecLine || got.SpecColumn != want.SpecColumn {
		t.Fatalf("offline issue = %+v, runtime violation = %+v", got, want)
	}
}

func TestReconcileValidatesTemplateMetadataAndDefersRenderedBytes(t *testing.T) {
	contract := strings.Replace(ruleContract, "description: Member\n", `description: Member
          headers:
            X-Token:
              required: true
              schema: {type: string, enum: [public]}
`, 1)
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", contract, `version: 1
rules:
  - id: invalid-metadata
    enabled: true
    operationId: createMember
    match: {query: {invalid: {exists: true}}}
    response:
      status: 200
      headers: {Content-Type: text/plain}
      template: '{{.Request.Query "payload"}}'
  - id: valid-metadata
    enabled: true
    operationId: createMember
    response:
      status: 200
      headers: {X-Token: public}
      template: '{{.Request.Query "payload"}}'
  - id: undeclared-status
    enabled: true
    operationId: createMember
    match: {query: {status: {exists: true}}}
    response:
      status: 418
      template: '{{.Request.Query "payload"}}'
`)
	service := loadPreparedRuleService(t, root)
	report, err := service.Reconcile(nil, "")
	if err != nil || report.ConflictCount != 3 || len(report.Violations) != 3 {
		t.Fatalf("Reconciliation = %+v, %v", report, err)
	}
	for i, want := range [][2]string{{"invalid-metadata", "parameter"}, {"invalid-metadata", "media-type"}, {"undeclared-status", "status"}} {
		if got := report.Violations[i]; got.RuleID != want[0] || got.Code != want[1] {
			t.Errorf("issue %d = %+v, want %v", i, got, want)
		}
	}

	request := httptest.NewRequest(http.MethodPost, "/members?payload=invalid-json", nil)
	request.Header.Set("Content-Type", "application/json")
	live := service.EvaluateRule(request, []byte(`{"name":"Ada"}`), "")
	if live.Err != nil || live.RuleID != "valid-metadata" || live.Status != http.StatusInternalServerError ||
		len(live.Violations) != 1 || live.Violations[0].Kind != "body" {
		t.Fatalf("runtime result = %+v", live)
	}
}

func TestReconcileUsesOneConflictCountInEveryServiceMode(t *testing.T) {
	contract := strings.Replace(ruleContract, "description: Member\n", `description: Member
          headers:
            X-Trace:
              required: true
              schema: {type: string}
`, 1)
	contract = strings.Replace(contract, "        '204':", `            text/plain:
              schema: {type: string}
        '202':
          description: Queued
          headers:
            X-Trace:
              required: true
              schema: {type: string}
          content:
            application/json:
              schema: {type: string}
        '204':`, 1)
	for _, tc := range []struct {
		mode                  string
		conflicts, advisories int
	}{
		{"strict", 12, 1},
		{"warning", 7, 6},
		{"disabled", 7, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\nvalidation: {mode: "+tc.mode+"}\n", contract, `version: 1
rules:
  - id: orphaned
    enabled: true
    operationId: missing
    validationMode: disabled
    response: {status: 200}
  - id: ambiguous
    enabled: true
    operationId: createMember
    response: {status: 200, body: 'untyped'}
  - id: unrenderable
    enabled: true
    operationId: createMember
    response: {status: 200, headers: {Content-Type: text/plain}, body: {name: Ada}}
  - id: unrenderable-undeclared-status
    enabled: true
    operationId: createMember
    response: {status: 418, body: {name: Ada}}
  - id: unrenderable-undeclared-media
    enabled: true
    operationId: createMember
    response: {status: 202, headers: {Content-Type: text/plain, X-Trace: keep}, body: {name: Ada}}
  - id: strict
    enabled: true
    operationId: createMember
    validationMode: strict
    response: {status: 202, body: 42}
  - id: advisory
    enabled: true
    operationId: createMember
    validationMode: warning
    response: {status: 202, headers: {X-Trace: keep}, body: 42}
  - id: skipped
    enabled: true
    operationId: createMember
    validationMode: disabled
    response: {status: 418}
  - id: inherits
    enabled: true
    operationId: createMember
    response: {status: 419}
`)
			service := loadPreparedRuleService(t, root)
			report, err := service.Reconcile(nil, "")
			if err != nil || report.Passed() || report.ConflictCount != tc.conflicts ||
				len(report.OrphanedRules) != 1 || report.OrphanedRules[0].RuleID != "orphaned" ||
				len(report.OrphanedRules[0].SuggestedOperationAnchors) != 0 {
				t.Fatalf("Reconciliation = %+v, %v", report, err)
			}
			byRule := make(map[string][]string)
			advisories := 0
			for _, issue := range report.Violations {
				byRule[issue.RuleID] = append(byRule[issue.RuleID], issue.Code)
				if issue.Severity == "advisory" {
					advisories++
				}
			}
			if advisories != tc.advisories || len(byRule["skipped"]) != 0 || len(byRule["strict"]) != 2 ||
				!slices.Equal(byRule["ambiguous"], fixedIssueCodes(tc.mode, "ambiguous-fixed-representation", "parameter")) ||
				!slices.Equal(byRule["unrenderable"], fixedIssueCodes(tc.mode, "invalid-fixed-representation", "parameter")) ||
				!slices.Equal(byRule["unrenderable-undeclared-status"], fixedIssueCodes(tc.mode, "invalid-fixed-representation", "status")) ||
				!slices.Equal(byRule["unrenderable-undeclared-media"], fixedIssueCodes(tc.mode, "invalid-fixed-representation", "media-type")) {
				t.Fatalf("issues = %+v", report.Violations)
			}
		})
	}
}

func fixedIssueCodes(mode, representation, metadata string) []string {
	if mode == "disabled" {
		return []string{representation}
	}
	return []string{representation, metadata}
}

func TestReconcileChecksStaticRulesWithExactRangeAndDefaultResponses(t *testing.T) {
	const contract = `openapi: 3.0.3
info: {title: Static responses, version: '1'}
paths:
  /status:
    get:
      operationId: readStatus
      responses:
        '200':
          description: Active
          headers:
            X-Trace:
              required: true
              schema: {type: string}
          content:
            application/json:
              schema: {type: object, required: [state], properties: {state: {type: string, enum: [active]}}}
        '204':
          description: Empty
        '2XX':
          description: Queued
          content:
            text/plain:
              schema: {type: string, enum: [queued]}
  /fallback:
    get:
      operationId: readFallback
      responses:
        default:
          description: Default
          content:
            application/json:
              schema: {type: integer}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", contract, `version: 1
rules:
  - id: exact
    enabled: true
    operationId: readStatus
    match: {query: {exact: {exists: true}}}
    response: {status: 200, headers: {X-Trace: keep}, fixture: active.json}
  - id: ranged
    enabled: true
    operationId: readStatus
    match: {query: {ranged: {exists: true}}}
    response: {status: 206, body: queued}
  - id: bodyless
    enabled: true
    operationId: readStatus
    match: {query: {bodyless: {exists: true}}}
    response: {status: 204, body: {state: active}}
  - id: empty
    enabled: true
    operationId: readStatus
    match: {query: {empty: {exists: true}}}
    response: {status: 200, headers: {X-Trace: keep}}
  - id: empty-fixture
    enabled: true
    operationId: readStatus
    match: {query: {fixture: {exists: true}}}
    response: {status: 200, headers: {X-Trace: keep}, fixture: empty.json}
  - id: default-only
    enabled: true
    operationId: readFallback
    response: {status: 451, body: 451}
`)
	fixtures := filepath.Join(root, ".specmoor", "fixtures")
	if err := os.Mkdir(fixtures, 0o755); err != nil {
		t.Fatal(err)
	}
	const active = `{"state":"active"}`
	activeFixture := filepath.Join(fixtures, "active.json")
	if err := os.WriteFile(activeFixture, []byte(active), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtures, "empty.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	service := loadPreparedRuleService(t, root)
	if err := os.WriteFile(activeFixture, []byte(`{"state":"archived"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := service.Reconcile(nil, "")
	if err != nil || report.ConflictCount != 2 || len(report.Violations) != 2 ||
		report.Violations[0].RuleID != "empty" || report.Violations[0].Code != "media-type" ||
		report.Violations[1].RuleID != "empty-fixture" || report.Violations[1].Code != "body" {
		t.Fatalf("Reconciliation = %+v, %v", report, err)
	}
	for _, tc := range []struct {
		target, rule, media, body string
		status                    int
	}{
		{"/status?exact", "exact", "application/json", active, 200},
		{"/status?ranged", "ranged", "text/plain", "queued", 206},
		{"/status?bodyless", "bodyless", "", "", 204},
		{"/status?empty", "empty", "application/problem+json", "", 500},
		{"/status?fixture", "empty-fixture", "application/problem+json", "", 500},
		{"/fallback", "default-only", "application/json", "451", 451},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			got := service.EvaluateRule(request, nil, "")
			if got.Err != nil || got.RuleID != tc.rule || got.Status != tc.status ||
				got.Headers.Get("Content-Type") != tc.media || string(got.Body) != tc.body {
				t.Fatalf("runtime result = %+v, body = %q", got, got.Body)
			}
		})
	}
}

func TestReconcilePrefersOperationThenCLIValidationMode(t *testing.T) {
	contract := strings.Replace(ruleContract, "paths:\n", `paths:
  /other:
    get:
      operationId: other
      responses:
        '204': {description: Empty}
`, 1)
	root := writeRuleService(t, `version: 1
contract: ../contract.yaml
validation: {mode: disabled}
operations:
  "POST /members": {validationMode: warning}
`, contract, `version: 1
rules:
  - id: operation-mode
    enabled: true
    operationId: createMember
    response: {status: 418}
  - id: cli-mode
    enabled: true
    operationId: other
    response: {status: 418}
`)
	service := loadPreparedRuleService(t, root)
	report, err := service.Reconcile(nil, config.Strict)
	if err != nil || report.ConflictCount != 1 || len(report.Violations) != 2 ||
		report.Violations[0].RuleID != "operation-mode" || report.Violations[0].Severity != "advisory" ||
		report.Violations[1].RuleID != "cli-mode" || report.Violations[1].Severity != "conflict" {
		t.Fatalf("Reconciliation = %+v, %v", report, err)
	}
}

func TestRuleActivationCompatibilityUnderDisabledValidation(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - {id: invalid-body, enabled: false, operationId: createMember, validationMode: disabled, response: {status: 200, body: {name: 42}}}
  - {id: pending, enabled: false, operationId: createMember, response: {status: 418, fixture: pending.json}}
`)
	result, err := service.Reconcile(nil, config.Disabled)
	if err != nil || !result.Passed() {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	byRule := make(map[string][]string)
	for _, issue := range result.Violations {
		if issue.Severity != "advisory" {
			t.Fatalf("issue = %+v", issue)
		}
		byRule[issue.RuleID] = append(byRule[issue.RuleID], issue.Code)
	}
	if !slices.Equal(byRule["invalid-body"], []string{"body"}) || !slices.Equal(byRule["pending"], []string{"missing-fixture", "status"}) {
		t.Fatalf("disabled findings = %+v", result)
	}
}
