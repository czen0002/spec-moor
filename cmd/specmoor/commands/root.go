package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

const (
	exitReportFailure = 1
	exitError         = 2
)

func Execute(ctx context.Context, version string) int {
	var configDir string
	root := &cobra.Command{
		Use: "specmoor", Short: "Simulate a Service from its Contract",
		Version: version, SilenceErrors: true, SilenceUsage: true,
		Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().StringVar(&configDir, "config", "", "Service configuration directory")
	root.AddCommand(initCommand(&configDir), validateCommand(&configDir), startCommand(&configDir), logsCommand(&configDir), diffCommand(&configDir))
	root.AddCommand(operationsCommand(&configDir), inspectCommand(&configDir), rulesCommand(&configDir), fixturesCommand(&configDir))
	root.AddCommand(validateRequestCommand(&configDir), validateResponseCommand(&configDir), generateCommand(&configDir), simulateCommand(&configDir))
	if err := root.ExecuteContext(ctx); err != nil {
		var outcome reportFailure
		if errors.As(err, &outcome) {
			return exitReportFailure
		}
		message := application.Diagnostic(err)
		if application.IsGitBaselineError(err) {
			message += " (use --base <file-path> to supply a file)"
		}
		fmt.Fprintln(root.ErrOrStderr(), message)
		return exitError
	}
	return 0
}

type reportFailure struct{}

func (reportFailure) Error() string { return "report contains failures" }

func commandMode(cmd *cobra.Command, value string) (application.ValidationMode, error) {
	mode := application.ValidationMode(value)
	if cmd.Flags().Changed("mode") && !mode.Valid() {
		return "", fmt.Errorf("invalid --mode %q (use strict, warning or disabled)", value)
	}
	return mode, nil
}

func checkFormat(format string) error {
	if format != "text" && format != "json" {
		return fmt.Errorf("invalid --format %q (use text or json)", format)
	}
	return nil
}

func writeJSON(w io.Writer, value any) error {
	return json.NewEncoder(w).Encode(value)
}
