package application

import (
	"fmt"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/validation"
)

type ValidationMode = config.ValidationMode

type ValidationReport struct {
	Mode     ValidationMode `json:"mode"`
	Contract string         `json:"contract"`
	Passed   bool           `json:"passed"`
	reconciliation.Result
}

// Validate reconciles a candidate Service without requiring a baseline.
func Validate(startDir, configDir string, mode ValidationMode) (ValidationReport, []string, error) {
	if mode != "" && !mode.Valid() {
		return ValidationReport{}, nil, fmt.Errorf("invalid validation mode %q", mode)
	}
	service, err := LoadService(startDir, configDir)
	if err != nil {
		return ValidationReport{}, nil, err
	}
	defer service.Close()

	result, err := service.Reconcile(nil, mode)
	if err != nil {
		return ValidationReport{}, nil, err
	}
	return ValidationReport{
		Mode:     validation.EffectiveMode(mode, service.Config.Validation.Mode),
		Contract: service.Contract.Sources().Root(),
		Passed:   result.Passed(),
		Result:   result,
	}, service.Warnings, nil
}
