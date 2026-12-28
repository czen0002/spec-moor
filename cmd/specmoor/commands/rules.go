package commands

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/spf13/cobra"
)

func rulesCommand(configDir *string) *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use: "rules", Short: "Discover and create Rules in a Service", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.PersistentFlags().StringVar(&format, "format", "text", "Output format (text or json)")
	cmd.AddCommand(rulesListCommand(configDir, &format), ruleInspectCommand(configDir, &format), scaffoldCommand(configDir, &format, true))
	return cmd
}

func rulesListCommand(configDir, format *string) *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the Service's configured Rules", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormat(*format); err != nil {
				return err
			}
			in, err := commandInput(cmd, *configDir, "")
			if err != nil {
				return err
			}
			discovery, err := application.DiscoverRules(in)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), discovery.Warnings)
			out := cmd.OutOrStdout()
			if *format == "json" {
				items := make([]ruleJSON, 0, len(discovery.Rules))
				for _, summary := range discovery.Rules {
					items = append(items, projectRule(summary))
				}
				return writeJSON(out, struct {
					Rules []ruleJSON `json:"rules"`
				}{items})
			}
			return writeRules(out, discovery.Rules)
		},
	}
}

func ruleInspectCommand(configDir, format *string) *cobra.Command {
	return &cobra.Command{
		Use: "inspect <id>", Short: "Show a Rule's configuration and findings", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormat(*format); err != nil {
				return err
			}
			in, err := commandInput(cmd, *configDir, "")
			if err != nil {
				return err
			}
			discovery, err := application.DiscoverRules(in)
			if err != nil {
				return err
			}
			summary, err := discovery.Inspect(args[0])
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), discovery.Warnings)
			out := cmd.OutOrStdout()
			if *format == "json" {
				return writeJSON(out, ruleInspectionJSON{
					ruleJSON: projectRule(summary), Bound: summary.Bound, Filename: summary.Filename,
					Fixture: summary.Fixture, Matchers: summary.Matchers, Findings: summary.Findings,
				})
			}
			return writeRuleInspection(out, summary)
		},
	}
}

type ruleJSON struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Anchor   string `json:"anchor"`
	Priority int    `json:"priority"`
	Source   string `json:"source"`
	Status   int    `json:"status"`
}

type ruleInspectionJSON struct {
	ruleJSON
	Bound    bool                   `json:"bound"`
	Filename string                 `json:"filename"`
	Fixture  string                 `json:"fixture,omitempty"`
	Matchers []string               `json:"matchers"`
	Findings []reconciliation.Issue `json:"findings"`
}

func projectRule(summary application.RuleSummary) ruleJSON {
	return ruleJSON{
		ID: summary.ID, Enabled: summary.Enabled, Anchor: summary.Anchor,
		Priority: summary.Priority, Source: summary.Source, Status: summary.Status,
	}
}

func writeRules(w io.Writer, summaries []application.RuleSummary) error {
	if len(summaries) == 0 {
		_, err := fmt.Fprintln(w, "No Rules found")
		return err
	}
	var output strings.Builder
	table := tabwriter.NewWriter(&output, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tSTATE\tANCHOR\tPRIORITY\tSOURCE\tSTATUS")
	for _, summary := range summaries {
		fmt.Fprintf(table, "%q\t%s\t%q\t%d\t%s\t%d\n", summary.ID, ruleState(summary.Enabled), summary.Anchor,
			summary.Priority, summary.Source, summary.Status)
	}
	table.Flush()
	_, err := io.WriteString(w, output.String())
	return err
}

func writeRuleInspection(w io.Writer, summary application.RuleSummary) error {
	var output strings.Builder
	table := tabwriter.NewWriter(&output, 0, 4, 2, ' ', 0)
	fmt.Fprintf(table, "Rule ID\t%q\nState\t%s\nAnchor\t%q\nPriority\t%d\nSource\t%s\nStatus\t%d\n",
		summary.ID, ruleState(summary.Enabled), summary.Anchor, summary.Priority, summary.Source, summary.Status)
	fmt.Fprintf(table, "Bound\t%t\nFile\t%q\n", summary.Bound, summary.Filename)
	if summary.Fixture != "" {
		fmt.Fprintf(table, "Fixture\t%q\n", summary.Fixture)
	}
	fmt.Fprintf(table, "Matchers\t%s\n", displayList(summary.Matchers, ", "))
	table.Flush()
	if len(summary.Findings) != 0 {
		fmt.Fprintln(&output, "Findings")
		for _, issue := range summary.Findings {
			fmt.Fprintf(&output, "  %s: %s (%s)\n", issue.Severity, issue.Reason, issue.Code)
		}
	}
	_, err := io.WriteString(w, output.String())
	return err
}

func ruleState(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}
