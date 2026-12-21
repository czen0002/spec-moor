package commands

import (
	"fmt"
	"io"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func diffCommand(configDir *string) *cobra.Command {
	var base, format string
	var failOnConflict, failOnBreaking bool
	cmd := &cobra.Command{
		Use: "diff", Short: "Compare the candidate Contract with a baseline", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormat(format); err != nil {
				return err
			}
			service, err := application.LoadService("", *configDir)
			if err != nil {
				return err
			}
			defer service.Close()
			printWarnings(cmd.ErrOrStderr(), service.Warnings)
			report, err := service.Diff(base)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if format == "json" {
				err = writeJSON(out, report)
			} else {
				err = writeDiff(out, report)
			}
			if err == nil && ((failOnConflict && report.ConflictCount > 0) || (failOnBreaking && report.BreakingCount > 0)) {
				return reportFailure{}
			}
			return err
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "Baseline Git ref or Contract file (default HEAD)")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	cmd.Flags().BoolVar(&failOnConflict, "fail-on-conflict", false, "Exit 1 when Reconciliation finds conflicts")
	cmd.Flags().BoolVar(&failOnBreaking, "fail-on-breaking", false, "Exit 1 when the diff finds breaking changes")
	return cmd
}

func writeDiff(w io.Writer, report application.DiffReport) error {
	var output strings.Builder
	fmt.Fprintf(&output, "Base %s\nRevision %s\n%d breaking change(s)\n", report.Base, report.Revision, report.BreakingCount)
	for _, change := range report.Changes {
		fmt.Fprintf(&output, "%s: %s\n", change.Code, change.Summary)
	}
	for _, impact := range report.ImpactedRules {
		fmt.Fprintf(&output, "Impacted Rule %q (%s)\n", impact.RuleID, impact.OperationAnchor)
	}
	if _, err := io.WriteString(w, output.String()); err != nil {
		return err
	}
	return writeReconciliation(w, report.Reconciliation)
}
