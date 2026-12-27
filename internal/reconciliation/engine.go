// Package reconciliation evaluates the Rules of a candidate Snapshot.
package reconciliation

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/rules"
	"github.com/czen/specmoor/internal/validation"
)

const (
	conflict = "conflict"
	advisory = "advisory"
)

type Result struct {
	ConflictCount     int                    `json:"conflictCount"`
	OrphanedRules     []OrphanedRule         `json:"orphanedRules"`
	Violations        []Issue                `json:"violations"`
	MigrationHints    []MigrationHint        `json:"migrationHints"`
	AmbiguityWarnings []rules.MatcherWarning `json:"ambiguityWarnings"`
}

func (r Result) Passed() bool { return r.ConflictCount == 0 }

type OrphanedRule struct {
	RuleID                    string   `json:"ruleId"`
	Enabled                   bool     `json:"enabled"`
	Severity                  string   `json:"severity"`
	OperationAnchor           string   `json:"operationAnchor"`
	SuggestedOperationAnchors []string `json:"suggestedOperationAnchors"`
}

type MigrationHint struct {
	RuleID                   string `json:"ruleId"`
	OperationAnchor          string `json:"operationAnchor"`
	SuggestedOperationAnchor string `json:"suggestedOperationAnchor"`
}

type Issue struct {
	RuleID          string  `json:"ruleId"`
	OperationAnchor string  `json:"operationAnchor"`
	Code            string  `json:"code"`
	Reason          string  `json:"reason"`
	Severity        string  `json:"severity"`
	Pointer         *string `json:"pointer,omitempty"`
	ParameterName   string  `json:"parameterName,omitempty"`
	SpecFile        string  `json:"specFile,omitempty"`
	SpecLine        int     `json:"specLine,omitempty"`
	SpecColumn      int     `json:"specColumn,omitempty"`
}

// Evaluate checks a candidate's compiled Rules. An optional baseline supplies
// coordinates for Orphaned Rules originally bound by ID.
func Evaluate(candidate, baseline *contract.Contract, engine *rules.Engine, validator validation.ResponseMetadataValidator, operationModes map[string]config.ValidationMode, defaultMode config.ValidationMode) (Result, error) {
	result := Result{
		OrphanedRules: []OrphanedRule{}, Violations: []Issue{}, MigrationHints: []MigrationHint{},
		AmbiguityWarnings: engine.MatcherWarnings(),
	}
	for _, rule := range engine.Rules() {
		if rule.FixtureMissing() {
			result.Violations = append(result.Violations, Issue{
				RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(),
				Code: "missing-fixture", Reason: "referenced Fixture is missing", Severity: advisory,
			})
		}
		op, bound := rule.Operation()
		if !bound {
			severity := advisory
			if rule.Enabled() {
				severity = conflict
				result.ConflictCount++
			}
			result.OrphanedRules = append(result.OrphanedRules, OrphanedRule{
				RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(),
				Enabled: rule.Enabled(), Severity: severity,
				SuggestedOperationAnchors: suggestions(candidate, baseline, rule.ConfiguredAnchor()),
			})
			continue
		}
		if rule.ConfiguredAnchor() != op.Anchor() {
			result.MigrationHints = append(result.MigrationHints, MigrationHint{
				RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(), SuggestedOperationAnchor: op.Anchor(),
			})
		}
		mode := config.Strict
		if rule.Enabled() {
			mode = validation.EffectiveMode(rule.ValidationMode(), operationModes[op.Anchor()], defaultMode)
		}
		issues, err := checkRule(rule, &op, validator, mode)
		if err != nil {
			return Result{}, fmt.Errorf("reconcile Rule %q: %w", rule.ID(), err)
		}
		for _, issue := range issues {
			if !rule.Enabled() {
				issue.Severity = advisory
			} else if issue.Severity == conflict {
				result.ConflictCount++
			}
			result.Violations = append(result.Violations, issue)
		}
	}
	return result, nil
}

func checkRule(rule *rules.Rule, op *contract.Operation, validator validation.ResponseMetadataValidator, mode config.ValidationMode) ([]Issue, error) {
	selection, _ := op.SelectResponse(rule.Status(), 0)
	representation := validation.NegotiateResponse(op, selection, nil, config.Disabled,
		&validation.RuleRepresentation{HasBody: rule.HasBody(), MediaType: rule.MediaType()})
	var headers http.Header
	var body []byte
	fixedErr := representation.Err
	metadataOnly := rule.Source() == rules.TemplateResponse || rule.FixtureMissing()
	if fixedErr == nil && !metadataOnly &&
		(mode != config.Disabled || rule.Source() == rules.InlineResponse) {
		headers, body, fixedErr = rule.Render(nil, representation.MediaType)
		if fixedErr != nil && !errors.Is(fixedErr, rules.ErrInlineBodyMediaType) {
			return nil, fixedErr
		}
	}

	issue := Issue{RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(), Severity: conflict}
	var issues []Issue
	if fixedErr != nil {
		issue.Code = "invalid-fixed-representation"
		if errors.Is(fixedErr, validation.ErrAmbiguousRuleMediaType) {
			issue.Code = "ambiguous-fixed-representation"
		}
		issue.Reason = fixedErr.Error()
		issues = append(issues, issue)
	}

	var findings []validation.Violation
	var err error
	switch {
	case mode == config.Disabled:
		return issues, nil
	case fixedErr != nil || metadataOnly:
		findings, err = validator.ValidateResponseMetadata(op, selection.Status, rule.ResponseHeaders(representation.MediaType))
	default:
		findings, err = validator.ValidateResponse(op, selection.Status, headers, body)
	}
	if err != nil {
		return nil, err
	}
	if mode == config.Warning {
		issue.Severity = advisory
	}
	for _, finding := range findings {
		// A missing Content-Type caused by the fixed representation failure is already reported.
		if fixedErr != nil && representation.MediaType == "" && finding.Kind == validation.MediaTypeViolation {
			continue
		}
		issue.Code, issue.Reason, issue.Pointer = string(finding.Kind), finding.Reason, finding.Pointer
		issue.ParameterName = finding.ParameterName
		issue.SpecFile, issue.SpecLine, issue.SpecColumn = finding.SpecFile, finding.SpecLine, finding.SpecColumn
		issues = append(issues, issue)
	}
	return issues, nil
}
