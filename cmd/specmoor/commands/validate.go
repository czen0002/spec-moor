package commands

import (
	"fmt"
	"io"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func validateCommand(configDir *string) *cobra.Command {
	var modeFlag, format string
	cmd := &cobra.Command{
		Use: "validate", Short: "Reconcile Rules against the candidate Contract", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormat(format); err != nil {
				return err
			}
			mode, err := commandMode(cmd, modeFlag)
			if err != nil {
				return err
			}
			report, warnings, err := application.Validate("", *configDir, mode)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)
			out := cmd.OutOrStdout()
			if format == "json" {
				err = writeJSON(out, report)
			} else {
				_, err = fmt.Fprintf(out, "Contract %s (%s)\n", report.Contract, report.Mode)
				if err == nil {
					err = writeReconciliation(out, report.Result)
				}
			}
			if err == nil && !report.Passed {
				return reportFailure{}
			}
			return err
		},
	}
	cmd.Flags().StringVar(&modeFlag, "mode", "", "Override the Service validation mode")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	return cmd
}

func printWarnings(w io.Writer, warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintln(w, warning)
	}
}

func writeReconciliation(w io.Writer, result application.ReconciliationResult) error {
	var output strings.Builder
	fmt.Fprintf(&output, "Reconciliation found %d conflict(s)\n", result.ConflictCount)
	for _, rule := range result.OrphanedRules {
		fmt.Fprintf(&output, "%s: Orphaned Rule %q (%s, enabled=%t)\n", rule.Severity, rule.RuleID, rule.OperationAnchor, rule.Enabled)
		if len(rule.SuggestedOperationAnchors) != 0 {
			fmt.Fprintf(&output, "  Suggested Operations: %s\n", strings.Join(rule.SuggestedOperationAnchors, ", "))
		}
	}
	for _, issue := range result.Violations {
		fmt.Fprintf(&output, "%s: Rule %q (%s): %s (%s)\n", issue.Severity, issue.RuleID, issue.OperationAnchor, issue.Reason, issue.Code)
	}
	for _, hint := range result.MigrationHints {
		fmt.Fprintf(&output, "Rule %q can migrate from %s to %s\n", hint.RuleID, hint.OperationAnchor, hint.SuggestedOperationAnchor)
	}
	_, err := io.WriteString(w, output.String())
	return err
}
