// Package reconciliation evaluates the Rules of a candidate Snapshot.
package reconciliation

import (
	"errors"
	"fmt"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/rules"
	"github.com/czen/specmoor/internal/validation"
)

const conflict = "conflict"

type Result struct {
	ConflictCount  int             `json:"conflictCount"`
	OrphanedRules  []OrphanedRule  `json:"orphanedRules"`
	Violations     []Issue         `json:"violations"`
	MigrationHints []MigrationHint `json:"migrationHints"`
}

func (r Result) Passed() bool { return r.ConflictCount == 0 }

type OrphanedRule struct {
	RuleID                    string   `json:"ruleId"`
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
	result := Result{OrphanedRules: []OrphanedRule{}, Violations: []Issue{}, MigrationHints: []MigrationHint{}}
	for _, rule := range engine.Rules() {
		op, bound := rule.Operation()
		if !bound {
			result.OrphanedRules = append(result.OrphanedRules, OrphanedRule{
				RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(),
				SuggestedOperationAnchors: suggestions(candidate, baseline, rule.ConfiguredAnchor()),
			})
			result.ConflictCount++
			continue
		}
		if rule.ConfiguredAnchor() != op.Anchor() {
			result.MigrationHints = append(result.MigrationHints, MigrationHint{
				RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(), SuggestedOperationAnchor: op.Anchor(),
			})
		}
		mode := validation.EffectiveMode(rule.ValidationMode(), operationModes[op.Anchor()], defaultMode)
		issues, err := checkRule(rule, &op, validator, mode)
		if err != nil {
			return Result{}, fmt.Errorf("reconcile Rule %q: %w", rule.ID(), err)
		}
		result.Violations = append(result.Violations, issues...)
		for _, issue := range issues {
			if issue.Severity == conflict {
				result.ConflictCount++
			}
		}
	}
	return result, nil
}

func checkRule(rule *rules.Rule, op *contract.Operation, validator validation.ResponseMetadataValidator, mode config.ValidationMode) ([]Issue, error) {
	selection, _ := op.SelectResponse(rule.Status(), 0)
	representation := validation.NegotiateResponse(op, selection, nil, config.Disabled,
		&validation.RuleRepresentation{HasBody: rule.HasBody(), MediaType: rule.MediaType()})
	issue := Issue{RuleID: rule.ID(), OperationAnchor: rule.ConfiguredAnchor(), Severity: conflict}
	if representation.Err != nil {
		issue.Code = "invalid-fixed-representation"
		if errors.Is(representation.Err, validation.ErrAmbiguousRuleMediaType) {
			issue.Code = "ambiguous-fixed-representation"
		}
		issue.Reason = representation.Err.Error()
		return []Issue{issue}, nil
	}
	if mode == config.Disabled && rule.Source() != rules.InlineResponse {
		return nil, nil
	}

	var findings []validation.Violation
	var err error
	if rule.Source() == rules.TemplateResponse {
		headers := rule.ResponseHeaders(representation.MediaType)
		findings, err = validator.ValidateResponseMetadata(op, selection.Status, headers)
	} else {
		headers, body, renderErr := rule.Render(nil, representation.MediaType)
		if errors.Is(renderErr, rules.ErrInlineBodyMediaType) {
			issue.Code, issue.Reason = "invalid-fixed-representation", renderErr.Error()
			return []Issue{issue}, nil
		}
		if renderErr != nil || mode == config.Disabled {
			return nil, renderErr
		}
		findings, err = validator.ValidateResponse(op, selection.Status, headers, body)
	}
	if err != nil {
		return nil, err
	}
	if mode == config.Warning {
		issue.Severity = "advisory"
	}
	issues := make([]Issue, 0, len(findings))
	for _, finding := range findings {
		issue.Code, issue.Reason, issue.Pointer = string(finding.Kind), finding.Reason, finding.Pointer
		issue.ParameterName = finding.ParameterName
		issue.SpecFile, issue.SpecLine, issue.SpecColumn = finding.SpecFile, finding.SpecLine, finding.SpecColumn
		issues = append(issues, issue)
	}
	return issues, nil
}
