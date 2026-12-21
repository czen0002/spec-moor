package application

import (
	"errors"
	"fmt"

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
	Reconciliation ReconciliationResult        `json:"reconciliation"`
}

// Diff loads the candidate Service, compares it with a baseline, and reconciles its Rules.
func Diff(startDir, configDir, base string) (DiffReport, []string, error) {
	service, err := LoadService(startDir, configDir)
	if err != nil {
		return DiffReport{}, nil, err
	}
	defer service.Close()

	report, err := service.Diff(base)
	return report, service.Warnings, err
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
		message := fmt.Sprintf("could not compare captured Contracts %q and %q", baseline.Identity, revision.Root())
		gitBaselineParse := baseline.FromGit && errors.Is(err, specdiff.ErrBaselineParse)
		if gitBaselineParse {
			message = fmt.Sprintf("could not parse Git baseline Contract at commit %q", baseline.Identity)
		}
		return DiffReport{}, &diffEngineError{message: message, err: err, gitBaselineParse: gitBaselineParse}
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

// IsGitBaselineError reports whether a diff failed to load or parse a Git baseline Contract.
func IsGitBaselineError(err error) bool {
	var loadError *specdiff.BaselineError
	if errors.As(err, &loadError) {
		return loadError.FromGit
	}
	var engineError *diffEngineError
	return errors.As(err, &engineError) && engineError.gitBaselineParse
}

type diffEngineError struct {
	message          string
	err              error
	gitBaselineParse bool
}

func (e *diffEngineError) Error() string { return e.message }

func (e *diffEngineError) Unwrap() error { return e.err }
