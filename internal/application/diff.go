package application

import (
	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/adapters/oasdiff"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/specdiff"
)

type DiffReport struct {
	Base           string                      `json:"base"`
	Revision       string                      `json:"revision"`
	BreakingCount  int                         `json:"breakingCount"`
	ConflictCount  int                         `json:"conflictCount"`
	Changes        []specdiff.Change           `json:"changes"`
	ImpactedRules  []reconciliation.RuleImpact `json:"impactedRules"`
	Reconciliation reconciliation.Result       `json:"reconciliation"`
}

// Diff compares the loaded candidate with a file or Git baseline and reconciles its Rules.
func (s *Service) Diff(base string) (DiffReport, error) {
	revision := s.Contract.Sources()
	baseline, err := specdiff.LoadBaseline(revision.Root(), base, libopenapi.Loader{})
	if err != nil {
		return DiffReport{}, err
	}
	diff, err := (oasdiff.Differ{}).Compare(baseline.Contract.Sources(), revision)
	if err != nil {
		return DiffReport{}, err
	}
	result, err := s.Reconcile(baseline.Contract, "")
	if err != nil {
		return DiffReport{}, err
	}
	return DiffReport{
		Base: baseline.Identity, Revision: revision.Root(),
		BreakingCount: diff.BreakingCount, ConflictCount: result.ConflictCount, Changes: diff.Changes,
		ImpactedRules:  reconciliation.ImpactedRules(baseline.Contract, s.ruleEngine, diff),
		Reconciliation: result,
	}, nil
}
