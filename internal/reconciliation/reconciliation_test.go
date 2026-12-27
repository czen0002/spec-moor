package reconciliation_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/rules"
)

func TestReconcileKeepsMethodPathBindingWhenOperationGainsID(t *testing.T) {
	candidate := newContract(t, contract.OperationDefinition{ID: "listMembers", Method: "GET", Path: "/members"})
	engine := loadRules(t, candidate, `version: 1
rules:
  - id: old-path
    enabled: true
    method: get
    path: /members
    response: {status: 204}
`)
	result, err := reconciliation.Evaluate(candidate, nil, engine, nil, nil, config.Disabled)
	if err != nil || !result.Passed() || len(result.OrphanedRules) != 0 || len(result.MigrationHints) != 1 {
		t.Fatalf("Reconciliation = %+v, %v", result, err)
	}
	hint := result.MigrationHints[0]
	if hint.RuleID != "old-path" || hint.OperationAnchor != "GET /members" || hint.SuggestedOperationAnchor != "listMembers" {
		t.Fatalf("migration hint = %+v", hint)
	}
}

func TestReconcileKeepsOperationIDBindingWhenPathMoves(t *testing.T) {
	baseline := newContract(t, contract.OperationDefinition{ID: "listMembers", Method: "GET", Path: "/members"})
	candidate := newContract(t, contract.OperationDefinition{ID: "listMembers", Method: "GET", Path: "/directory"})
	engine := loadRules(t, candidate, `version: 1
rules:
  - id: stable-id
    enabled: true
    operationId: listMembers
    response: {status: 204}
`)
	result, err := reconciliation.Evaluate(candidate, baseline, engine, nil, nil, config.Disabled)
	if err != nil || !result.Passed() || len(result.OrphanedRules) != 0 || len(result.MigrationHints) != 0 {
		t.Fatalf("Reconciliation = %+v, %v", result, err)
	}
}

func TestReconcileMigratedContractBindings(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := filepath.Join("../../testdata/contracts", version)
			loader := libopenapi.Loader{}
			baseline, err := loader.Load(filepath.Join(dir, "v1", "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			candidate, validator, release, err := loader.Compile(filepath.Join(dir, "v2", "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
			engine := loadRules(t, candidate, `version: 1
rules:
  - id: stable-id
    enabled: true
    operationId: listMembers
    response: {status: 200, body: 'directory'}
  - id: old-summary
    enabled: true
    method: get
    path: /summary
    response: {status: 200, body: 'summary'}
`)
			result, err := reconciliation.Evaluate(candidate, baseline, engine, validator, nil, config.Strict)
			if err != nil || result.ConflictCount != 1 || len(result.OrphanedRules) != 1 ||
				len(result.Violations) != 0 || len(result.MigrationHints) != 0 {
				t.Fatalf("Reconciliation = %+v, %v", result, err)
			}
			orphan := result.OrphanedRules[0]
			want := []string{"sampleFormats", "samplePattern", "listMembers"}
			if orphan.RuleID != "old-summary" || orphan.OperationAnchor != "GET /summary" ||
				!slices.Equal(orphan.SuggestedOperationAnchors, want) {
				t.Fatalf("Orphaned Rule = %+v, want old-summary and suggestions %v", orphan, want)
			}
		})
	}
}

func newContract(t *testing.T, operations ...contract.OperationDefinition) *contract.Contract {
	t.Helper()
	c, err := contract.New(contract.SourceBundle{}, operations)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func loadRules(t *testing.T, candidate *contract.Contract, source string) *rules.Engine {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rules", "bindings.yaml"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	engine, err := rules.Load(dir, candidate)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func TestReconcileRanksOrphanedRuleSuggestionsWithoutRebinding(t *testing.T) {
	baseline := newContract(t, contract.OperationDefinition{ID: "legacy", Method: "GET", Path: "/old/teams/summary"})
	candidate := newContract(t,
		contract.OperationDefinition{ID: "z-summary", Method: "GET", Path: "/city/teams/summary"},
		contract.OperationDefinition{ID: "a-summary", Method: "GET", Path: "/report/summary"},
		contract.OperationDefinition{ID: "same-method", Method: "GET", Path: "/old/teams/summaries"},
		contract.OperationDefinition{ID: "farther", Method: "GET", Path: "/widgets"},
		contract.OperationDefinition{Method: "POST", Path: "/old/teams/summary"},
		contract.OperationDefinition{ID: "two-suffix-segments", Method: "PUT", Path: "/other/teams/summary"},
	)
	engine := loadRules(t, candidate, `version: 1
rules:
  - id: orphaned-id
    enabled: true
    operationId: legacy
    response: {status: 204}
  - id: orphaned-path
    enabled: true
    method: delete
    path: /old/teams/summary
    response: {status: 204}
  - id: unknown-coordinates
    enabled: true
    operationId: missing
    response: {status: 204}
`)

	result, err := reconciliation.Evaluate(candidate, baseline, engine, nil, nil, config.Disabled)
	if err != nil || result.Passed() || result.ConflictCount != 3 || len(result.OrphanedRules) != 3 {
		t.Fatalf("Reconciliation = %+v, %v", result, err)
	}
	for i, want := range []struct {
		id, anchor  string
		suggestions []string
	}{
		{"orphaned-id", "legacy", []string{"a-summary", "z-summary", "same-method"}},
		{"orphaned-path", "DELETE /old/teams/summary", []string{"POST /old/teams/summary", "two-suffix-segments", "z-summary"}},
		{"unknown-coordinates", "missing", nil},
	} {
		got := result.OrphanedRules[i]
		if got.RuleID != want.id || got.OperationAnchor != want.anchor ||
			!slices.Equal(got.SuggestedOperationAnchors, want.suggestions) {
			t.Errorf("Orphaned Rule = %+v, want %+v", got, want)
		}
	}
}

func TestReconcileUsesNormalizedPathDistanceForOrphanedRuleSuggestions(t *testing.T) {
	candidate := newContract(t,
		contract.OperationDefinition{ID: "a-shorter", Method: "GET", Path: "/at"},
		contract.OperationDefinition{ID: "z-longer", Method: "GET", Path: "/cats"},
		contract.OperationDefinition{ID: "a-unrelated-method", Method: "POST", Path: "/at"},
	)
	engine := loadRules(t, candidate, `version: 1
rules:
  - id: old-path
    enabled: true
    method: get
    path: /cat
    response: {status: 204}
`)
	result, err := reconciliation.Evaluate(candidate, nil, engine, nil, nil, config.Disabled)
	if err != nil || result.ConflictCount != 1 || len(result.OrphanedRules) != 1 ||
		!slices.Equal(result.OrphanedRules[0].SuggestedOperationAnchors, []string{"z-longer", "a-shorter"}) {
		t.Fatalf("Reconciliation = %+v, %v", result, err)
	}
}

func TestReconcilePreservesTrailingSeparatorsInOrphanedRuleSuggestions(t *testing.T) {
	candidate := newContract(t,
		contract.OperationDefinition{ID: "z-shared", Method: "GET", Path: "/new/summary/"},
		contract.OperationDefinition{ID: "z-near", Method: "GET", Path: "/old/summary"},
		contract.OperationDefinition{ID: "a-far", Method: "GET", Path: "/widgets/"},
		contract.OperationDefinition{ID: "repeated-separator", Method: "POST", Path: "/new/summary//"},
		contract.OperationDefinition{ID: "without-separator", Method: "POST", Path: "/new/summary"},
	)
	engine := loadRules(t, candidate, `version: 1
rules:
  - id: old-get-path
    enabled: true
    method: get
    path: /old/summary/
    response: {status: 204}
  - id: old-delete-path
    enabled: true
    method: delete
    path: /old/summary/
    response: {status: 204}
`)
	result, err := reconciliation.Evaluate(candidate, nil, engine, nil, nil, config.Disabled)
	if err != nil || len(result.OrphanedRules) != 2 {
		t.Fatalf("Reconciliation = %+v, %v", result, err)
	}
	for i, want := range [][]string{{"z-shared", "z-near", "a-far"}, {"z-shared"}} {
		orphan := result.OrphanedRules[i]
		if !slices.Equal(orphan.SuggestedOperationAnchors, want) {
			t.Errorf("suggestions for %s = %v, want %v", orphan.OperationAnchor, orphan.SuggestedOperationAnchors, want)
		}
	}
}

func TestReconcileSuggestsIdenticalRootPathForOrphanedRule(t *testing.T) {
	candidate := newContract(t,
		contract.OperationDefinition{Method: "POST", Path: "/"},
		contract.OperationDefinition{Method: "POST", Path: "/widgets/"},
	)
	engine := loadRules(t, candidate, `version: 1
rules:
  - id: old-root
    enabled: true
    method: get
    path: /
    response: {status: 204}
`)
	result, err := reconciliation.Evaluate(candidate, nil, engine, nil, nil, config.Disabled)
	if err != nil || len(result.OrphanedRules) != 1 {
		t.Fatalf("Reconciliation = %+v, %v", result, err)
	}
	if got := result.OrphanedRules[0].SuggestedOperationAnchors; !slices.Equal(got, []string{"POST /"}) {
		t.Fatalf("suggestions for GET / = %v, want [POST /]", got)
	}
}

func TestRuleActivationOrphanWithMissingFixture(t *testing.T) {
	candidate := newContract(t, contract.OperationDefinition{ID: "current", Method: "GET", Path: "/items"})
	engine := loadRules(t, candidate, `version: 1
rules:
  - {id: draft, enabled: false, method: GET, path: /old/items, response: {status: 200, fixture: pending.json}}
`)
	result, err := reconciliation.Evaluate(candidate, nil, engine, nil, nil, config.Disabled)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Passed() || len(result.OrphanedRules) != 1 || result.OrphanedRules[0].Severity != "advisory" {
		t.Fatal(result)
	}
	orphan := result.OrphanedRules[0]
	if orphan.Enabled || !slices.Equal(orphan.SuggestedOperationAnchors, []string{"current"}) || len(result.Violations) != 1 || result.Violations[0].Code != "missing-fixture" || result.Violations[0].Severity != "advisory" {
		t.Fatal(result)
	}
}
