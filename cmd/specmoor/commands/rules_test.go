package commands_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type ruleDiscoveryJSON struct {
	ID       string
	Enabled  bool
	Anchor   string
	Priority int
	Source   string
	Status   int
	Bound    *bool
	Filename string
	Fixture  string
	Matchers []string
	Findings []ruleFindingJSON
}

type ruleFindingJSON struct {
	RuleID, OperationAnchor, Code, Reason, Severity string
}

func TestRuleDiscovery(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	ruleDir := filepath.Join(dir, ".specmoor", "rules")
	write(t, filepath.Join(ruleDir, "z.yaml"), `version: 1
rules:
  - id: z-orphaned
    enabled: true
    operationId: retiredOperation
    priority: 20
    response: {status: 200}
  - id: a-template
    enabled: false
    operationId: createBooking
    priority: 20
    response: {status: 200, template: '{"status":"SECRET-TEMPLATE"}'}
  - id: inline-invalid
    enabled: true
    operationId: createBooking
    validationMode: strict
    response: {status: 200, body: {status: SECRET-INLINE, SECRET-PAYLOAD-KEY: SECRET-PAYLOAD-VALUE}}
`)
	sample := filepath.Join(ruleDir, "bookings.yaml")
	write(t, sample, strings.Replace(read(t, sample), "    response:", `    match:
      headers: {Authorization: {exact: SECRET}}
      query: {trip: {regex: '^SECRET-REGEX$'}}
      body:
        - {path: '$.items[?(@.token == "SECRET-JSONPATH")]', exists: true}
    response:`, 1)+`  - id: orphaned
    enabled: false
    operationId: removedOperation
    response: {status: 200}
  - id: missing-fixture
    enabled: false
    method: POST
    path: /bookings
    response: {status: 200, fixture: missing.json}
`)
	schema := filepath.Join(dir, "openapi", "schemas.json")
	contractSchema := strings.Replace(read(t, schema), `"Booking": {`, `"Booking": {"additionalProperties": {"type": "integer"},`, 1)
	write(t, schema, strings.Replace(contractSchema, `"status": {"type": "string",`, `"note": {"type": "string"}, "status": {"type": "string",`, 1))
	write(t, filepath.Join(dir, ".specmoor", "fixtures", "booking-confirmed.json"), `{"status":"confirmed","note":"SECRET-FIXTURE"}`)

	t.Run("inventory order and list fields", func(t *testing.T) {
		out, diag := runCLI(t, filepath.Join(dir, "openapi"), 0, "rules", "list", "--format", "json")
		var result struct{ Rules []ruleDiscoveryJSON }
		decode(t, out, &result)
		var ids []string
		for _, rule := range result.Rules {
			ids = append(ids, rule.ID)
			if rule.Bound != nil || rule.Filename != "" || rule.Fixture != "" || rule.Matchers != nil || rule.Findings != nil {
				t.Fatalf("inspection fields appeared in the list: %s", out)
			}
		}
		if !slices.Equal(ids, []string{"booking-confirmed", "orphaned", "missing-fixture", "z-orphaned", "a-template", "inline-invalid"}) || diag != "" {
			t.Fatalf("unexpected inventory: stdout=%s stderr=%s", out, diag)
		}
		first := result.Rules[0]
		if !first.Enabled || first.Anchor != "createBooking" || first.Priority != 0 || first.Source != "fixture" || first.Status != 200 ||
			result.Rules[1].Enabled || result.Rules[1].Anchor != "removedOperation" || result.Rules[1].Source != "empty" ||
			result.Rules[3].Priority != 20 || result.Rules[4].Priority != 20 || result.Rules[4].Source != "template" ||
			result.Rules[5].Source != "inline" {
			t.Fatalf("unexpected inventory metadata: %s", out)
		}
		out, diag = runCLI(t, dir, 0, "--config", ".specmoor", "rules", "list")
		for _, want := range []string{"booking-confirmed", "createBooking", "fixture", "200", "enabled", "disabled", "removedOperation"} {
			if !strings.Contains(out, want) || diag != "" {
				t.Fatalf("missing %q from inventory: stdout=%s stderr=%s", want, out, diag)
			}
		}
		if strings.Contains(out+diag, "SECRET") {
			t.Fatalf("inventory leaked a value: stdout=%s stderr=%s", out, diag)
		}
	})

	t.Run("inspect exposes safe metadata", func(t *testing.T) {
		out, diag := runCLI(t, dir, 0, "rules", "inspect", "booking-confirmed", "--format", "json")
		if !strings.Contains(out, `"enabled":true`) || strings.Contains(out+diag, "SECRET") {
			t.Fatalf("unexpected inspection: stdout=%s stderr=%s", out, diag)
		}
		var result ruleDiscoveryJSON
		decode(t, out, &result)
		if !result.Enabled || result.ID != "booking-confirmed" || result.Anchor != "createBooking" || result.Status != 200 ||
			result.Source != "fixture" || result.Bound == nil || !*result.Bound || result.Filename != "rules/bookings.yaml" ||
			result.Fixture != "booking-confirmed.json" || result.Findings == nil || len(result.Findings) != 0 || diag != "" {
			t.Fatalf("unexpected inspection: stdout=%s stderr=%s", out, diag)
		}
		wantMatchers := []string{`match.body exists`, `match.header["authorization"] exact`, `match.query["trip"] regex`}
		if !slices.Equal(result.Matchers, wantMatchers) {
			t.Fatalf("matchers = %v, want %v", result.Matchers, wantMatchers)
		}
		out, diag = runCLI(t, dir, 0, "rules", "inspect", "booking-confirmed")
		for _, want := range []string{"booking-confirmed", "enabled", "createBooking", "200", "rules/bookings.yaml", "booking-confirmed.json", "true", "authorization", "exact", "match.body"} {
			if !strings.Contains(out, want) || diag != "" {
				t.Fatalf("missing %q from inspection: stdout=%s stderr=%s", want, out, diag)
			}
		}
		if strings.Contains(out+diag, "SECRET") {
			t.Fatalf("inspection leaked a value: stdout=%s stderr=%s", out, diag)
		}
	})

	t.Run("findings are informational and contain only safe data", func(t *testing.T) {
		for _, test := range []struct {
			id, anchor, code, severity string
			enabled, bound             bool
		}{
			{"orphaned", "removedOperation", "orphaned-rule", "advisory", false, false},
			{"z-orphaned", "retiredOperation", "orphaned-rule", "conflict", true, false},
			{"missing-fixture", "POST /bookings", "missing-fixture", "advisory", false, true},
			{"inline-invalid", "createBooking", "body", "conflict", true, true},
		} {
			t.Run(test.id, func(t *testing.T) {
				out, diag := runCLI(t, dir, 0, "rules", "inspect", test.id, "--format", "json")
				var result ruleDiscoveryJSON
				decode(t, out, &result)
				if result.Enabled != test.enabled || result.Bound == nil || *result.Bound != test.bound ||
					result.Anchor != test.anchor || len(result.Findings) == 0 || result.Matchers == nil || diag != "" || strings.Contains(out+diag, "SECRET") {
					t.Fatalf("unexpected finding metadata: stdout=%s stderr=%s", out, diag)
				}
				for _, issue := range result.Findings {
					if issue.RuleID != test.id || issue.OperationAnchor != test.anchor {
						t.Fatalf("inspection includes an unrelated finding: %+v", issue)
					}
				}
				if !slices.ContainsFunc(result.Findings, func(issue ruleFindingJSON) bool {
					return issue.Code == test.code && issue.Severity == test.severity && issue.Reason != ""
				}) {
					t.Fatalf("missing %s %s finding: %s", test.severity, test.code, out)
				}
				out, diag = runCLI(t, dir, 0, "rules", "inspect", test.id)
				if !strings.Contains(out, test.code) || !strings.Contains(out, test.severity) || strings.Contains(out+diag, "SECRET") {
					t.Fatalf("unexpected text finding: stdout=%s stderr=%s", out, diag)
				}
			})
		}
		for _, format := range []string{"text", "json"} {
			out, diag := runCLI(t, dir, 0, "rules", "inspect", "a-template", "--format", format)
			if strings.Contains(out+diag, "SECRET") || !strings.Contains(out, "template") || diag != "" {
				t.Fatalf("unexpected template inspection: stdout=%s stderr=%s", out, diag)
			}
		}
	})
}

func TestRuleDiscoveryErrors(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	for _, test := range []struct {
		name       string
		args       []string
		diagnostic string
	}{
		{"unknown ID", []string{"rules", "inspect", "SECRET-UNKNOWN", "--format", "json"}, "unknown Rule"},
		{"standalone list", []string{"rules", "list", "--contract", "openapi/api.yaml"}, "--contract"},
		{"standalone inspect", []string{"rules", "inspect", "booking-confirmed", "--contract", "openapi/api.yaml"}, "--contract"},
		{"blank Service path", []string{"rules", "list", "--config="}, "--config"},
		{"unknown format", []string{"rules", "list", "--format", "yaml"}, "--format"},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, diag := runCLI(t, dir, 2, test.args...)
			if out != "" || !strings.Contains(diag, test.diagnostic) || strings.Contains(diag, "SECRET") {
				t.Fatalf("stdout=%s stderr=%s", out, diag)
			}
		})
	}

	lateRule := filepath.Join(dir, ".specmoor", "rules", "z-bad.yaml")
	for _, test := range []struct {
		name, contents, diagnostic string
	}{
		{"wrong YAML type", "version: 1\nrules: SECRET-YAML\n", "invalid Rule configuration value"},
		{"malformed YAML", "version: 1\nrules: [SECRET-YAML-SYNTAX\n", "invalid Rule YAML"},
		{"missing enabled Fixture", `version: 1
rules:
  - id: missing-fixture
    enabled: true
    operationId: createBooking
    response: {status: 200, fixture: missing.json}
`, "Fixture is missing"},
		{"invalid JSONPath", `version: 1
rules:
  - id: invalid-path
    enabled: false
    operationId: createBooking
    match: {body: [{path: '$.items[?(@.token == "SECRET-INVALID-PATH")', exact: SECRET-VALUE}]}
    response: {status: 200}
`, "invalid JSONPath"},
		{"invalid regex", `version: 1
rules:
  - id: invalid-regex
    enabled: false
    operationId: createBooking
    match: {headers: {Authorization: {regex: '(SECRET-INVALID-REGEX'}}}
    response: {status: 200}
`, "invalid regex"},
		{"invalid template", `version: 1
rules:
  - id: invalid-template
    enabled: false
    operationId: createBooking
    response: {status: 200, template: 'SECRET-TEMPLATE {{'}
`, "invalid response template"},
	} {
		t.Run(test.name, func(t *testing.T) {
			write(t, lateRule, test.contents)
			for _, args := range [][]string{{"rules", "list", "--format", "json"}, {"rules", "inspect", "booking-confirmed"}} {
				out, diag := runCLI(t, dir, 2, args...)
				if out != "" || !strings.Contains(diag, test.diagnostic) || strings.Contains(diag, "SECRET") {
					t.Fatalf("stdout=%s stderr=%s", out, diag)
				}
			}
		})
	}
}

func TestRuleDiscoveryEmpty(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	if err := os.Remove(filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")); err != nil {
		t.Fatal(err)
	}
	out, diag := runCLI(t, dir, 0, "rules", "list", "--format", "json")
	var result struct{ Rules []ruleDiscoveryJSON }
	decode(t, out, &result)
	if result.Rules == nil || len(result.Rules) != 0 || diag != "" {
		t.Fatalf("empty inventory: stdout=%s stderr=%s", out, diag)
	}
	out, diag = runCLI(t, dir, 0, "rules", "list")
	if !strings.Contains(out, "No Rules") || diag != "" {
		t.Fatalf("empty inventory: stdout=%s stderr=%s", out, diag)
	}
}

func TestRuleDiscoveryWarnings(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	service := filepath.Join(dir, ".specmoor", "service.yaml")
	write(t, service, read(t, service)+"  unknownOperation: {validationMode: warning}\n")
	rule := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
	contents := strings.Replace(read(t, rule), "    response:", "    match: {headers: {Authorization: {exact: SECRET-WARNING-MATCHER}}}\n    response:", 1)
	write(t, rule, contents+`  - id: competing-rule
    enabled: true
    operationId: createBooking
    match: {headers: {Authorization: {exact: SECRET-WARNING-MATCHER}}}
    response: {status: 200, fixture: booking-confirmed.json}
`)
	for _, args := range [][]string{
		{"rules", "list", "--format", "json"},
		{"rules", "inspect", "booking-confirmed", "--format", "json"},
	} {
		t.Run(args[1], func(t *testing.T) {
			out, diag := runCLI(t, dir, 0, args...)
			if !json.Valid([]byte(out)) || !strings.Contains(out, `"id":"booking-confirmed"`) {
				t.Fatalf("expected one JSON result for booking-confirmed: stdout=%s stderr=%s", out, diag)
			}
			for _, warning := range []struct{ marker, diagnostic string }{
				{"unresolved Operation override", `unresolved Operation override "unknownOperation"`},
				{"have identical matchers", `Rules "booking-confirmed" and "competing-rule" have identical matchers`},
			} {
				if strings.Contains(out, warning.marker) || strings.Count(diag, warning.diagnostic) != 1 {
					t.Fatalf("expected %q once and only on stderr: stdout=%s stderr=%s", warning.diagnostic, out, diag)
				}
			}
			if strings.Contains(out+diag, "SECRET") {
				t.Fatalf("warning exposed a predicate value: stdout=%s stderr=%s", out, diag)
			}
		})
	}
}
