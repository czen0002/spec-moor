package application

import (
	"errors"
	"path"
	"path/filepath"

	"github.com/czen/specmoor/internal/reconciliation"
)

// RuleSummary describes a configured Rule using safe metadata and findings.
type RuleSummary struct {
	ID, Anchor, Source, Filename, Fixture string
	Enabled, Bound                        bool
	Priority, Status                      int
	Matchers                              []string
	Findings                              []reconciliation.Issue
}

// ListRules describes every Rule in a Service in file and declaration order.
func ListRules(in Input) ([]RuleSummary, error) {
	if in.ContractPath != "" {
		return nil, errors.New("Rule discovery requires a Service")
	}
	service, err := LoadService(in.StartDir, in.ConfigDir)
	if err != nil {
		return nil, err
	}
	defer service.Close()

	report, err := service.Reconcile(nil, "")
	if err != nil {
		return nil, err
	}
	findings := make(map[string][]reconciliation.Issue)
	for _, issue := range report.Violations {
		findings[issue.RuleID] = append(findings[issue.RuleID], issue)
	}
	for _, orphan := range report.OrphanedRules {
		findings[orphan.RuleID] = append(findings[orphan.RuleID], reconciliation.Issue{
			RuleID: orphan.RuleID, OperationAnchor: orphan.OperationAnchor,
			Code: "orphaned-rule", Reason: "the configured Operation is absent from the Contract", Severity: orphan.Severity,
		})
	}

	inventory := service.ruleEngine.Rules()
	summaries := make([]RuleSummary, 0, len(inventory))
	for _, rule := range inventory {
		_, bound := rule.Operation()
		issues := findings[rule.ID()]
		if issues == nil {
			issues = []reconciliation.Issue{}
		}
		summaries = append(summaries, RuleSummary{
			ID: rule.ID(), Anchor: rule.ConfiguredAnchor(), Source: string(rule.Source()),
			Filename: path.Join("rules", rule.Filename()), Fixture: filepath.ToSlash(rule.FixturePath()),
			Enabled: rule.Enabled(), Bound: bound, Priority: rule.Priority(), Status: rule.Status(),
			Matchers: rule.MatcherDescriptions(), Findings: issues,
		})
	}
	return summaries, nil
}

// InspectRule describes one Rule by ID, including Rules with findings.
func InspectRule(in Input, id string) (RuleSummary, error) {
	summaries, err := ListRules(in)
	if err != nil {
		return RuleSummary{}, err
	}
	for _, summary := range summaries {
		if summary.ID == id {
			return summary, nil
		}
	}
	return RuleSummary{}, errors.New("unknown Rule ID")
}
