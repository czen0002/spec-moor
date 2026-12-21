package application

import (
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/validation"
)

type ReconciliationResult = reconciliation.Result

// Reconcile evaluates the loaded candidate Service for activation.
// A nil baseline leaves previous Contract coordinates unavailable.
func (s *Service) Reconcile(baseline *contract.Contract, cliMode config.ValidationMode) (reconciliation.Result, error) {
	defaultMode := validation.EffectiveMode(cliMode, s.Config.Validation.Mode)
	return reconciliation.Evaluate(s.Contract, baseline, s.ruleEngine, s.validator, s.OperationModes, defaultMode)
}
