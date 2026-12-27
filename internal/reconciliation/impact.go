package reconciliation

import (
	"cmp"
	"slices"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/rules"
	"github.com/czen/specmoor/internal/specdiff"
)

type RuleImpact struct {
	Enabled         bool   `json:"enabled"`
	RuleID          string `json:"ruleId"`
	OperationAnchor string `json:"operationAnchor"`
	ChangeIndexes   []int  `json:"changeIndexes"`
}

// ImpactedRules attributes changes at their final indexes to each Rule's Operation.
func ImpactedRules(baseline *contract.Contract, engine *rules.Engine, report specdiff.Report) []RuleImpact {
	impacts := []RuleImpact{}
	byBase, byRevision := make(map[string][]int), make(map[string][]int)
	for i, change := range report.Changes {
		for _, anchor := range change.BaseOperationAnchors {
			byBase[anchor] = append(byBase[anchor], i)
		}
		for _, anchor := range change.RevisionOperationAnchors {
			byRevision[anchor] = append(byRevision[anchor], i)
		}
	}
	if len(byBase) == 0 && len(byRevision) == 0 {
		return impacts
	}

	for _, rule := range engine.Rules() {
		anchor := rule.ConfiguredAnchor()
		var indexes []int
		if previous, ok := baseline.ResolveOperation(anchor); ok {
			indexes = append(indexes, byBase[previous.Anchor()]...)
		}
		if operation, bound := rule.Operation(); bound {
			indexes = append(indexes, byRevision[operation.Anchor()]...)
		}
		if len(indexes) != 0 {
			slices.Sort(indexes)
			impacts = append(impacts, RuleImpact{RuleID: rule.ID(), Enabled: rule.Enabled(), OperationAnchor: anchor, ChangeIndexes: slices.Compact(indexes)})
		}
	}
	slices.SortFunc(impacts, func(a, b RuleImpact) int { return cmp.Compare(a.RuleID, b.RuleID) })
	return impacts
}
