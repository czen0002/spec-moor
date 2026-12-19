package application_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiffReconcilesTheCapturedCandidateAfterAnIsolatedEnumNarrowing(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is not on PATH")
	}
	const candidate = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /status:
    get:
      operationId: readStatus
      responses:
        '200':
          description: Status
          content:
            application/json:
              schema: {$ref: './status.json'}
  /control:
    get:
      operationId: readControl
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", candidate, `version: 1
rules:
  - id: archived-status
    operationId: readStatus
    match: {query: {archived: {exists: true}}}
    response: {status: 200, body: {state: archived}}
  - id: active-status
    operationId: readStatus
    response: {status: 200, body: {state: active}}
  - id: control
    operationId: readControl
    response: {status: 204}
`)
	const baseSchema = `{"type":"object","properties":{"state":{"type":"string","enum":["active","archived"]}}}`
	const narrowSchema = `{"type":"object","properties":{"state":{"type":"string","enum":["active"]}}}`
	writeGenerationFile(t, root, "status.json", baseSchema)
	commitDiffBaseline(t, root)
	writeGenerationFile(t, root, "status.json", narrowSchema)
	service := loadPreparedRuleService(t, root)
	writeGenerationFile(t, root, "status.json", baseSchema)

	report, err := service.Diff("")
	if err != nil {
		t.Fatal(err)
	}
	offline, err := service.Reconcile(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if report.BreakingCount != 0 || report.ConflictCount != 1 || report.ConflictCount != offline.ConflictCount ||
		report.ConflictCount != report.Reconciliation.ConflictCount {
		t.Fatalf("diff = %+v, offline = %+v", report, offline)
	}
	if got := report.Reconciliation.Violations; len(got) != 1 || got[0].RuleID != "archived-status" || got[0].Code != "body" {
		t.Fatalf("expected one body violation for archived-status, got %+v", got)
	}
	if len(report.Changes) != 1 || report.Changes[0].Code != "response-property-enum-value-removed" ||
		report.Changes[0].BaseLocation == nil || filepath.Base(report.Changes[0].BaseLocation.SpecFile) != "status.json" ||
		report.Changes[0].RevisionLocation == nil || filepath.Base(report.Changes[0].RevisionLocation.SpecFile) != "status.json" {
		t.Fatalf("expected the isolated enum change in status.json, got %+v", report.Changes)
	}
	if len(report.ImpactedRules) != 2 {
		t.Fatalf("expected both readStatus Rules to be impacted, got %+v", report.ImpactedRules)
	}
	for i, wantID := range []string{"active-status", "archived-status"} {
		impact := report.ImpactedRules[i]
		if impact.RuleID != wantID || impact.OperationAnchor != "readStatus" || !slices.Equal(impact.ChangeIndexes, []int{0}) {
			t.Fatalf("impact = %+v, want Rule %q at change 0", impact, wantID)
		}
	}
}

func commitDiffBaseline(t *testing.T, repo string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"add", "contract.yaml", "status.json"}, {"commit", "-qm", "baseline"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=SpecMoor Test", "-c", "user.email=test@example.test", "-c", "commit.gpgSign=false", "-c", "core.hooksPath=."}, args...)...)
		cmd.Dir = repo
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") {
				cmd.Env = append(cmd.Env, entry)
			}
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func TestDiffUsesTheRemovedOperationsBaselineMethodAndPath(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /new/status:
    get:
      operationId: currentStatus
      responses:
        '204': {description: Empty}
  /legacy/dispatch:
    post:
      operationId: dispatch
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: legacy-status
    operationId: legacyStatus
    response: {status: 204}
`)
	const previousOperation = `  /legacy/status:
    get:
      operationId: legacyStatus
      responses:
        '204': {description: Empty}
`
	writeGenerationFile(t, root, "base.yaml", revision+previousOperation)
	service := loadPreparedRuleService(t, root)
	report, err := service.Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	offline, err := service.Reconcile(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	orphaned := report.Reconciliation.OrphanedRules
	if report.ConflictCount != 1 || report.ConflictCount != offline.ConflictCount ||
		len(offline.OrphanedRules) != 1 || len(offline.OrphanedRules[0].SuggestedOperationAnchors) != 0 ||
		len(orphaned) != 1 || orphaned[0].RuleID != "legacy-status" ||
		!slices.Equal(orphaned[0].SuggestedOperationAnchors, []string{"currentStatus"}) {
		t.Fatalf("diff = %+v, offline = %+v", report, offline)
	}
	if len(report.ImpactedRules) != 1 || report.ImpactedRules[0].RuleID != "legacy-status" ||
		!slices.Equal(report.ImpactedRules[0].ChangeIndexes, []int{0}) ||
		!slices.Equal(report.Changes[0].OperationAnchors, []string{"legacyStatus"}) {
		t.Fatalf("expected the removed Operation's change and impact, got %+v", report)
	}
}

func TestDiffRetainsRuleBindingWhenAnOperationGainsAnID(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /status:
    get:
      operationId: readStatus
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: status
    method: GET
    path: /status
    response: {status: 204}
`)
	writeGenerationFile(t, root, "base.yaml", strings.Replace(revision, "      operationId: readStatus\n", "", 1))
	service := loadPreparedRuleService(t, root)
	report, err := service.Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	hints := report.Reconciliation.MigrationHints
	if report.ConflictCount != 0 || len(hints) != 1 || hints[0].RuleID != "status" ||
		hints[0].OperationAnchor != "GET /status" || hints[0].SuggestedOperationAnchor != "readStatus" {
		t.Fatalf("expected retained binding and migration hint, got %+v", report.Reconciliation)
	}
	if len(report.ImpactedRules) != 1 || report.ImpactedRules[0].RuleID != "status" ||
		!slices.Equal(report.ImpactedRules[0].ChangeIndexes, []int{0}) ||
		!slices.Equal(report.Changes[0].OperationAnchors, []string{"readStatus"}) {
		t.Fatalf("expected the ID addition and Rule impact, got %+v", report)
	}
}

func TestDiffReconcilesIdenticalCaptures(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: invalid-member
    operationId: createMember
    response: {status: 200, body: {name: 42}}
`)
	report, err := service.Diff(service.Contract.Sources().Root())
	if err != nil {
		t.Fatal(err)
	}
	if report.ConflictCount != 1 || report.Changes == nil || len(report.Changes) != 0 ||
		report.ImpactedRules == nil || len(report.ImpactedRules) != 0 {
		t.Fatalf("expected a conflict without any changes or impacted Rules, got %+v", report)
	}
}

func TestDiffAttributesTemplatePathChangesToTheOldRuleBinding(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /widgets/{current}:
    get:
      parameters:
        - name: current
          in: path
          required: true
          schema: {type: string}
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: old-widget
    method: GET
    path: /widgets/{previous}
    response: {status: 204}
`)
	writeGenerationFile(t, root, "base.yaml", strings.ReplaceAll(revision, "current", "previous"))
	service := loadPreparedRuleService(t, root)
	report, err := service.Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Reconciliation.OrphanedRules) != 1 || len(report.ImpactedRules) != 1 ||
		report.ImpactedRules[0].RuleID != "old-widget" || len(report.ImpactedRules[0].ChangeIndexes) == 0 {
		t.Fatalf("expected the old Rule to be impacted and orphaned, got %+v", report)
	}
	for _, i := range report.ImpactedRules[0].ChangeIndexes {
		if !slices.Equal(report.Changes[i].OperationAnchors, []string{"GET /widgets/{current}"}) {
			t.Fatalf("impact refers to an unrelated change %+v", report.Changes[i])
		}
	}
}
