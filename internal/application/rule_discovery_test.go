package application_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/czen/specmoor/internal/application"
)

func TestRuleDiscoveryReadsRepairedInputsOnEveryCall(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".specmoor")
	writeService(t, dir, "version: 1\ncontract: ../contract.yaml\n")
	ruleDir := filepath.Join(dir, "rules")
	fixtureDir := filepath.Join(dir, "fixtures")
	for _, path := range []string{ruleDir, fixtureDir} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(ruleDir, "members.yaml")
	if err := os.WriteFile(path, []byte(`version: 1
rules:
  - id: members
    enabled: false
    operationId: listMembers
    match: {query: {group: {exists: true}}}
    response: {status: 200, fixture: members.json}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	input := application.Input{StartDir: root}
	for range 2 {
		summary, err := application.InspectRule(input, "members")
		if err != nil || summary.Enabled || !summary.Bound || len(summary.Matchers) != 1 ||
			len(summary.Findings) != 1 || summary.Findings[0].Code != "missing-fixture" {
			t.Fatalf("inspection = %+v, %v", summary, err)
		}
		summary.Matchers[0] = "changed by caller"
		summary.Findings[0].Code = "changed by caller"
	}
	fixture := filepath.Join(fixtureDir, "members.json")
	if err := os.WriteFile(fixture, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	summaries, err := application.ListRules(input)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("inventory after Fixture repair = %+v, %v", summaries, err)
	}
	for _, issue := range summaries[0].Findings {
		if issue.Code == "missing-fixture" {
			t.Fatalf("inspection retained stale Fixture state: %+v", summaries[0])
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	summaries, err = application.ListRules(input)
	if err != nil || summaries == nil || len(summaries) != 0 {
		t.Fatalf("inventory after Rule removal = %+v, %v", summaries, err)
	}
	if _, err := application.InspectRule(input, "members"); err == nil {
		t.Fatal("inspection retained the removed Rule")
	}
	if _, err := application.ListRules(application.Input{ContractPath: filepath.Join(root, "contract.yaml")}); err == nil {
		t.Fatal("inventory accepted a standalone Contract")
	}
}
