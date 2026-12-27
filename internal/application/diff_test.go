package application_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/specdiff"
	"github.com/czen/specmoor/internal/testgit"
)

func TestDiffReconcilesTheCapturedCandidateAfterAnIsolatedEnumNarrowing(t *testing.T) {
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
    enabled: true
    operationId: readStatus
    match: {query: {archived: {exists: true}}}
    response: {status: 200, body: {state: archived}}
  - id: active-status
    enabled: true
    operationId: readStatus
    response: {status: 200, body: {state: active}}
  - id: control
    enabled: true
    operationId: readControl
    response: {status: 204}
`)
	const baseSchema = `{"type":"object","properties":{"state":{"type":"string","enum":["active","archived"]}}}`
	const narrowSchema = `{"type":"object","properties":{"state":{"type":"string","enum":["active"]}}}`
	writeGenerationFile(t, root, "status.json", baseSchema)
	testgit.Init(t, root)
	testgit.Run(t, root, "add", "contract.yaml", "status.json")
	testgit.Run(t, root, "commit", "-qm", "baseline")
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
    enabled: true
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
    enabled: true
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

func TestDiffFollowsRuleBindingsWhenAnOperationIDIsReused(t *testing.T) {
	const baseline = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /one:
    get:
      operationId: previousID
      responses:
        '204': {description: Empty}
`
	const other = `  /other:
    get:
      operationId: previousID
      responses:
        '204': {description: Empty}
        '200':
          description: Status
          content:
            application/json:
              schema:
                type: object
                properties:
                  state: {type: string, enum: [active, archived]}
`
	const rules = `version: 1
rules:
  - id: by-current-id
    enabled: true
    operationId: currentID
    response: {status: 204}
  - id: by-path
    enabled: true
    method: GET
    path: /one
    response: {status: 204}
  - id: by-previous-id
    enabled: true
    operationId: previousID
    response: {status: 204}
`
	const idChanged = "api-operation-id-removed"
	revision := strings.Replace(baseline, "previousID", "currentID", 1) + other
	for _, test := range []struct {
		name, base, revision string
		oldIDChanges         []string
	}{
		{"added Operation", baseline, revision, []string{idChanged, "endpoint-added"}},
		{"modified Operation", baseline + strings.Replace(other, "previousID", "otherID", 1),
			strings.Replace(revision, "[active, archived]", "[active]", 1),
			[]string{idChanged, idChanged, "response-property-enum-value-removed"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", test.revision, rules)
			writeGenerationFile(t, root, "base.yaml", test.base)
			service := loadPreparedRuleService(t, root)
			report, err := service.Diff(filepath.Join(root, "base.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			want := map[string][]string{
				"by-current-id":  {idChanged},
				"by-path":        {idChanged},
				"by-previous-id": test.oldIDChanges,
			}
			if len(report.ImpactedRules) != len(want) || report.ConflictCount != 0 {
				t.Errorf("expected three affected Rules and no conflicts, got %+v", report)
			}
			for _, impact := range report.ImpactedRules {
				var codes []string
				for _, i := range impact.ChangeIndexes {
					codes = append(codes, report.Changes[i].Code)
				}
				slices.Sort(codes)
				if !slices.Equal(codes, want[impact.RuleID]) {
					t.Errorf("changes for %s = %v, want %v", impact.RuleID, codes, want[impact.RuleID])
				}
			}
		})
	}
}

func TestDiffReconcilesIdenticalCaptures(t *testing.T) {
	service := loadRuleService(t, `version: 1
rules:
  - id: invalid-member
    enabled: true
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
    enabled: true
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

func TestDiffAttributesSharedPathChangesToARemovedOperationsRule(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /status:
    summary: After
    post:
      operationId: updateStatus
      responses:
        '204': {description: Empty}
`
	const previousGet = `    get:
      operationId: readStatus
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: read-status
    enabled: true
    operationId: readStatus
    response: {status: 204}
  - id: update-status
    enabled: true
    operationId: updateStatus
    response: {status: 204}
`)
	writeGenerationFile(t, root, "base.yaml", strings.Replace(revision, "After", "Before", 1)+previousGet)
	service := loadPreparedRuleService(t, root)
	report, err := service.Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	orphaned := report.Reconciliation.OrphanedRules
	if len(orphaned) != 1 || orphaned[0].RuleID != "read-status" || len(report.ImpactedRules) != 2 {
		t.Fatalf("expected both Rules to be affected and read-status to be orphaned, got %+v", report)
	}
	want := map[string][]string{
		"read-status":   {"api-removed-without-deprecation", "path-summary-changed"},
		"update-status": {"path-summary-changed"},
	}
	for _, impact := range report.ImpactedRules {
		var codes []string
		for _, i := range impact.ChangeIndexes {
			change := report.Changes[i]
			codes = append(codes, change.Code)
			if change.Code == "path-summary-changed" && !slices.Equal(change.OperationAnchors, []string{"readStatus", "updateStatus"}) {
				t.Errorf("shared Path Item anchors = %v, want readStatus and updateStatus", change.OperationAnchors)
			}
		}
		slices.Sort(codes)
		if !slices.Equal(codes, want[impact.RuleID]) {
			t.Errorf("changes for %s = %v, want %v", impact.RuleID, codes, want[impact.RuleID])
		}
	}
}

func TestDiffReportsSharedPathChangesAfterRemovingBothOperations(t *testing.T) {
	const contract = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /a: {$ref: './revision-path.yaml'}
  /b: {$ref: './revision-path.yaml'}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", contract, `version: 1
rules:
  - id: read-a
    enabled: true
    method: GET
    path: /a
    response: {status: 204}
  - id: read-b
    enabled: true
    method: GET
    path: /b
    response: {status: 204}
`)
	writeGenerationFile(t, root, "revision-path.yaml", `summary: After
servers:
  - url: 'https://{region}.example.com'
    variables:
      region: {default: current}
`)
	writeGenerationFile(t, root, "base.yaml", strings.ReplaceAll(contract, "revision-path.yaml", "base-path.yaml"))
	writeGenerationFile(t, root, "base-path.yaml", `summary: Before
servers:
  - url: 'https://{region}.example.com'
    variables:
      region: {default: previous}
get:
  responses:
    '204': {description: Empty}
`)
	service := loadPreparedRuleService(t, root)
	report, err := service.Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"path-summary-changed", "path-servers-changed"} {
		var anchors [][]string
		for _, change := range report.Changes {
			if change.Code == code {
				anchors = append(anchors, change.OperationAnchors)
				if !slices.Equal(change.BaseOperationAnchors, change.OperationAnchors) || len(change.RevisionOperationAnchors) != 0 {
					t.Errorf("expected only baseline Operations for %s, got %+v", code, change)
				}
			}
		}
		if len(anchors) != 2 || !slices.Equal(anchors[0], []string{"GET /a"}) || !slices.Equal(anchors[1], []string{"GET /b"}) {
			t.Errorf("expected separate %s rows for GET /a and GET /b, got %v", code, anchors)
		}
	}
}

func TestDiffAttributesSharedSecuritySchemeChangesToOperationsThatUseIt(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
security:
  - sharedKey: []
components:
  securitySchemes:
    sharedKey: {type: apiKey, in: header, name: X-Current-Key}
    unusedKey: {type: apiKey, in: header, name: X-Current-Unused}
paths:
  /a:
    get:
      operationId: readProtected
      responses:
        '204': {description: Empty}
  /b:
    get:
      operationId: readPublic
      security: []
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: protected
    enabled: true
    operationId: readProtected
    response: {status: 204}
  - id: public
    enabled: true
    operationId: readPublic
    response: {status: 204}
`)
	writeGenerationFile(t, root, "base.yaml", strings.ReplaceAll(revision, "X-Current-", "X-Previous-"))
	service := loadPreparedRuleService(t, root)
	report, err := service.Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.ImpactedRules) != 1 || report.ImpactedRules[0].RuleID != "protected" ||
		len(report.ImpactedRules[0].ChangeIndexes) != 1 {
		t.Fatalf("expected one security scheme change to affect only the protected Rule, got %+v", report)
	}
	change := report.Changes[report.ImpactedRules[0].ChangeIndexes[0]]
	if change.Code != "api-security-component-api-key-name-changed" || !slices.Equal(change.OperationAnchors, []string{"readProtected"}) {
		t.Fatalf("unexpected security scheme change %+v", change)
	}
}

func TestDiffAttributesStructuralSecuritySchemeChangesToRules(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
security: [{auth: []}]
components:
  securitySchemes:
    auth: {type: http, scheme: bearer, description: Current}
    unused: {type: http, scheme: bearer, description: Current}
paths:
  /secure:
    get:
      operationId: readSecure
      responses:
        '204': {description: Empty}
  /public:
    get:
      operationId: readPublic
      security: []
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: secure
    enabled: true
    operationId: readSecure
    response: {status: 204}
  - id: public
    enabled: true
    operationId: readPublic
    response: {status: 204}
`)
	writeGenerationFile(t, root, "base.yaml", strings.ReplaceAll(revision, "Current", "Previous"))
	report, err := loadPreparedRuleService(t, root).Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.ImpactedRules) != 1 || report.ImpactedRules[0].RuleID != "secure" ||
		len(report.ImpactedRules[0].ChangeIndexes) != 1 {
		t.Fatalf("expected only the secure Rule to be affected by the shared security scheme change, got %+v", report)
	}
	change := report.Changes[report.ImpactedRules[0].ChangeIndexes[0]]
	if change.Code != "contract-component-securitySchemes-changed" || !slices.Equal(change.OperationAnchors, []string{"readSecure"}) {
		t.Fatalf("unexpected security scheme change %+v", change)
	}
	if !slices.ContainsFunc(report.Changes, func(change specdiff.Change) bool {
		return change.Code == "contract-component-securitySchemes-changed" && change.OperationAnchors != nil && len(change.OperationAnchors) == 0
	}) {
		t.Errorf("expected the unused security scheme change to have an empty Operation anchor array, got %+v", report.Changes)
	}
}

func TestDiffAttributesContractServerChangesToInheritingRules(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Current, version: v1}
servers:
  - url: 'https://{region}.example.com'
    variables:
      region: {default: current}
paths:
  /status:
    get:
      operationId: readStatus
      responses:
        '204': {description: Empty}
    post:
      operationId: updateStatus
      servers: [{url: 'https://operation.example.com'}]
      responses:
        '204': {description: Empty}
  /local:
    servers: [{url: 'https://path.example.com'}]
    get:
      operationId: readLocal
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: read-status
    enabled: true
    operationId: readStatus
    response: {status: 204}
  - id: update-status
    enabled: true
    operationId: updateStatus
    response: {status: 204}
  - id: read-local
    enabled: true
    operationId: readLocal
    response: {status: 204}
`)
	baseline := strings.NewReplacer("Current", "Previous", "default: current", "default: previous").Replace(revision)
	writeGenerationFile(t, root, "base.yaml", baseline)
	report, err := loadPreparedRuleService(t, root).Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.ImpactedRules) != 1 || report.ImpactedRules[0].RuleID != "read-status" ||
		len(report.ImpactedRules[0].ChangeIndexes) != 1 {
		t.Fatalf("expected only read-status to be affected by the server change, got %+v", report)
	}
	change := report.Changes[report.ImpactedRules[0].ChangeIndexes[0]]
	if change.Code != "contract-server-variables-changed" || !slices.Equal(change.OperationAnchors, []string{"readStatus"}) {
		t.Fatalf("expected the Contract server change to affect readStatus, got %+v", change)
	}
	if !slices.ContainsFunc(report.Changes, func(change specdiff.Change) bool {
		return change.Code == "contract-title-changed" && len(change.OperationAnchors) == 0
	}) {
		t.Errorf("expected an unattributed Contract title change, got %+v", report.Changes)
	}
}

func TestDiffAttributesPathServerChangesToInheritingRules(t *testing.T) {
	const revision = `openapi: 3.1.0
info: {title: Service report, version: v1}
paths:
  /status:
    summary: Current
    servers:
      - url: 'https://{region}.example.com'
        variables:
          region: {default: current}
    get:
      operationId: readStatus
      responses:
        '204': {description: Empty}
    post:
      operationId: updateStatus
      servers: [{url: 'https://operation.example.com'}]
      responses:
        '204': {description: Empty}
`
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: read-status
    enabled: true
    operationId: readStatus
    response: {status: 204}
  - id: update-status
    enabled: true
    operationId: updateStatus
    response: {status: 204}
`)
	baseline := strings.NewReplacer("Current", "Previous", "default: current", "default: previous").Replace(revision)
	writeGenerationFile(t, root, "base.yaml", baseline)
	report, err := loadPreparedRuleService(t, root).Diff(filepath.Join(root, "base.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"read-status":   {"path-servers-changed", "path-summary-changed"},
		"update-status": {"path-summary-changed"},
	}
	if len(report.ImpactedRules) != len(want) {
		t.Fatalf("expected both Rules to be affected by the Path Item summary, got %+v", report)
	}
	for _, impact := range report.ImpactedRules {
		var codes []string
		for _, i := range impact.ChangeIndexes {
			change := report.Changes[i]
			codes = append(codes, change.Code)
			if change.Code == "path-servers-changed" && !slices.Equal(change.OperationAnchors, []string{"readStatus"}) {
				t.Errorf("expected the Path Item server change to affect readStatus, got %+v", change)
			}
		}
		slices.Sort(codes)
		if !slices.Equal(codes, want[impact.RuleID]) {
			t.Errorf("changes for %s = %v, want %v", impact.RuleID, codes, want[impact.RuleID])
		}
	}
}

func TestDiffAttributesPathServerOverridesWhenAnOperationGainsAnID(t *testing.T) {
	const noOverride = `openapi: 3.1.0
info: {title: Service report, version: v1}
servers: [{url: 'https://contract.example.com'}]
paths:
  /status:
    get:
      responses:
        '204': {description: Empty}
    post:
      operationId: updateStatus
      servers: [{url: 'https://operation.example.com'}]
      responses:
        '204': {description: Empty}
`
	override := strings.Replace(noOverride, "  /status:\n", "  /status:\n    servers: [{url: 'https://path.example.com'}]\n", 1)
	for _, tc := range []struct{ action, baseline, revision string }{
		{"removed", override, noOverride},
		{"added", noOverride, override},
	} {
		t.Run(tc.action, func(t *testing.T) {
			revision := strings.Replace(tc.revision, "    get:\n", "    get:\n      operationId: readStatus\n", 1)
			root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", revision, `version: 1
rules:
  - id: read-status
    enabled: true
    operationId: readStatus
    response: {status: 204}
  - id: update-status
    enabled: true
    operationId: updateStatus
    response: {status: 204}
`)
			writeGenerationFile(t, root, "base.yaml", tc.baseline)
			report, err := loadPreparedRuleService(t, root).Diff(filepath.Join(root, "base.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if len(report.ImpactedRules) != 1 || report.ImpactedRules[0].RuleID != "read-status" {
				t.Fatalf("expected only read-status to be affected, got %+v", report.ImpactedRules)
			}
			for _, i := range report.ImpactedRules[0].ChangeIndexes {
				change := report.Changes[i]
				if change.Code == "path-servers-"+tc.action && slices.Equal(change.OperationAnchors, []string{"GET /status", "readStatus"}) {
					return
				}
			}
			t.Errorf("expected read-status to be affected by the Path Item server %s, got %+v", tc.action, report)
		})
	}
}
