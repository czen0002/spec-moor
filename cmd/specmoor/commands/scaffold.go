package commands

import (
	"fmt"
	"io"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func fixturesCommand(configDir *string) *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use: "fixtures", Short: "Create Fixtures in a Service", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.PersistentFlags().StringVar(&format, "format", "text", "Output format (text or json)")
	cmd.AddCommand(scaffoldCommand(configDir, &format, false))
	return cmd
}

func scaffoldCommand(configDir, format *string, withRule bool) *cobra.Command {
	var generation generationFlags
	var withFixture bool
	cmd := &cobra.Command{
		Use: "generate <anchor>", Short: "Create a Fixture from one validated response",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormat(*format); err != nil {
				return err
			}
			options, err := generation.options(cmd, args[0])
			if err != nil {
				return err
			}
			in, err := commandInput(cmd, *configDir, "")
			if err != nil {
				return err
			}
			var result application.Created
			if withRule {
				result, err = application.ScaffoldRule(in, options, withFixture)
			} else {
				result, err = application.GenerateFixture(in, options)
			}
			if err := generationResult(cmd.ErrOrStderr(), result.Warnings, err); err != nil {
				return err
			}
			return writeCreated(cmd.OutOrStdout(), *format, result)
		},
	}
	if withRule {
		cmd.Use = "init <anchor>"
		cmd.Short = "Create a disabled Rule from one validated response"
		cmd.Flags().BoolVar(&withFixture, "with-fixture", false, "Create and reference a new Fixture")
	}
	generation.register(cmd)
	return cmd
}

func writeCreated(w io.Writer, format string, result application.Created) error {
	if format == "json" {
		return writeJSON(w, struct {
			RuleID string   `json:"ruleId,omitempty"`
			Paths  []string `json:"paths"`
		}{result.RuleID, result.Paths})
	}
	var output strings.Builder
	if result.RuleID != "" {
		fmt.Fprintln(&output, "Disabled Rule:", result.RuleID)
	}
	for _, path := range result.Paths {
		fmt.Fprintln(&output, "Created", path)
	}
	_, err := io.WriteString(w, output.String())
	return err
}
