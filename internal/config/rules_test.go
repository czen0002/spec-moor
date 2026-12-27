package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
)

func TestRuleFilesLoadInOrderWithExplicitNullBody(t *testing.T) {
	dir := t.TempDir()
	if rules, err := config.LoadRules(dir); err != nil || len(rules) != 0 {
		t.Fatalf("missing rules directory = %v, %v", rules, err)
	}
	writeRuleFile(t, dir, "z.yaml", `version: 1
rules:
  - id: fallback
    enabled: true
    method: get
    path: /members
    response: {status: 204}
`)
	writeRuleFile(t, dir, "a.yaml", `version: 1
rules:
  - id: explicit-null
    enabled: true
    operationId: listMembers
    response: {status: 200, body: null}
`)
	writeRuleFile(t, dir, "ignore.txt", "invalid")
	rules, err := config.LoadRules(dir)
	if err != nil || len(rules) != 2 {
		t.Fatalf("loaded Rules = %v, %v", rules, err)
	}
	if rules[0].ID != "explicit-null" || rules[0].Response.Body == nil ||
		string(rules[0].Response.Body.JSON) != "null" || rules[1].Response.Body != nil ||
		rules[1].Method != "GET" || rules[1].ID != "fallback" {
		t.Fatalf("loaded Rules = %+v", rules)
	}
	writeRuleFile(t, dir, "b.yaml", `version: 1
rules:
  - id: explicit-null
    enabled: true
    operationId: listMembers
    response: {status: 200}
`)
	if _, err := config.LoadRules(dir); err == nil || !strings.Contains(err.Error(), "a.yaml") ||
		!strings.Contains(err.Error(), "b.yaml") || !strings.Contains(err.Error(), "explicit-null") {
		t.Fatalf("duplicate Rule error = %v", err)
	}
}

func writeRuleFile(t *testing.T, dir, name, content string) {
	t.Helper()
	rules := filepath.Join(dir, "rules")
	if err := os.MkdirAll(rules, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rules, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRuleFileRejectsInvalidConfiguration(t *testing.T) {
	for _, test := range []struct {
		name     string
		document string
		want     string
	}{
		{"version", "version: 2\nrules: []\n", "unsupported configuration version"},
		{"fractional version", "version: 1.1\nrules: []\n", "expected an integer"},
		{"missing ID", "version: 1\nrules: [{response: {status: 200}}]\n", "requires an ID"},
		{"missing anchor", ruleConfiguration("", "response: {status: 200}"), "operationId or method and path"},
		{"partial anchor", ruleConfiguration("method: GET", "response: {status: 200}"), "operationId or method and path"},
		{"multiple anchors", ruleConfiguration("operationId: listMembers, method: GET, path: /members", "response: {status: 200}"), "operationId or method and path"},
		{"bad mode", ruleConfiguration("operationId: listMembers", "validationMode: debug, response: {status: 200}"), "validationMode"},
		{"bad status", ruleConfiguration("operationId: listMembers", "response: {status: 600}"), "status"},
		{"fractional status", ruleConfiguration("operationId: listMembers", "response: {status: 200.5}"), "expected an integer"},
		{"fractional priority", ruleConfiguration("operationId: listMembers", "priority: 0.1, response: {status: 200}"), "expected an integer"},
		{"conflicting body sources", ruleConfiguration("operationId: listMembers", "response: {status: 200, body: null, template: ''}"), "at most one"},
		{"invalid predicate", ruleConfiguration("operationId: listMembers", "match: {query: {id: {exact: '1', exists: true}}}, response: {status: 200}"), "exact, regex or exists"},
		{"invalid explicit boolean", ruleConfiguration("operationId: listMembers", "match: {query: {id: {exists: !!bool invalid}}}, response: {status: 200}"), "expected a boolean"},
		{"invalid exists", ruleConfiguration("operationId: listMembers", "match: {query: {id: {exists: 'false'}}}, response: {status: 200}"), "expected a boolean"},
		{"unknown key", ruleConfiguration("operationId: listMembers", "response: {status: 200, json: null}"), "unknown configuration field"},
		{"extra document", "version: 1\nrules: []\n---\nversion: 1\nrules: []\n", "expected one YAML document"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRuleFile(t, dir, "invalid.yaml", test.document)
			if _, err := config.LoadRules(dir); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("load error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestRuleFileDoesNotExposeMalformedValues(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "invalid.yaml", ruleConfiguration("operationId: listMembers", "response: {status: 200, headers: s3cr3tQ-value}"))
	_, err := config.LoadRules(dir)
	if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "s3cr3tQ") {
		t.Fatalf("load error = %v", err)
	}
}

func TestRuleFileDoesNotExposeBodyPredicateExpressions(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "invalid.yaml", ruleConfiguration("operationId: listMembers",
		`match: {body: [{path: '$.items[?(@.token == "s3cr3tQ")]', exists: 'true'}]}, response: {status: 200}`))
	_, err := config.LoadRules(dir)
	if err == nil || !strings.Contains(err.Error(), "match.body.exists: expected a boolean") ||
		strings.Contains(err.Error(), "s3cr3tQ") {
		t.Fatalf("load error = %v, want safe body predicate context", err)
	}
}

func ruleConfiguration(anchor, fields string) string {
	if anchor != "" {
		anchor += ", "
	}
	return "version: 1\nrules: [{id: test, enabled: true, " + anchor + fields + "}]\n"
}

func TestRuleActivation(t *testing.T) {
	for _, tc := range []struct {
		name, field    string
		valid, enabled bool
	}{
		{"true", "enabled: true, ", true, true},
		{"false", "enabled: false, ", true, false},
		{"omitted", "", false, false},
		{"null", "enabled: null, ", false, false},
		{"quoted", "enabled: 'true', ", false, false},
		{"quoted tagged boolean", "enabled: !!bool 'true', ", false, false},
		{"number", "enabled: 1, ", false, false},
		{"string", "enabled: private-value, ", false, false},
		{"invalid tag value", "enabled: !!bool private-value, ", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRuleFile(t, dir, "rule.yaml", "version: 1\nrules: [{id: booking, "+tc.field+"operationId: book, response: {status: 200}}]\n")
			defs, err := config.LoadRules(dir)
			if tc.valid {
				if err != nil || len(defs) != 1 || defs[0].Enabled != tc.enabled {
					t.Fatalf("loaded definitions = %+v, err = %v", defs, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "booking") || !strings.Contains(err.Error(), "enabled") || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("unsafe or missing activation diagnostic: %v", err)
			}
		})
	}
}

func TestRuleActivationDuplicateAcrossStates(t *testing.T) {
	dir := t.TempDir()
	def := ruleConfiguration("operationId: listMembers", "response: {status: 200}")
	writeRuleFile(t, dir, "active.yaml", def)
	writeRuleFile(t, dir, "inactive.yaml", strings.Replace(def, "enabled: true", "enabled: false", 1))
	if _, err := config.LoadRules(dir); err == nil || !strings.Contains(err.Error(), "duplicate Rule ID") {
		t.Fatalf("duplicate across files = %v", err)
	}
}
