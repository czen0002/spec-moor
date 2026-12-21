package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/spf13/cobra"
)

const (
	exitConflict = 1
	exitError    = 2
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
	if err := root.ExecuteContext(ctx); err != nil {
		var outcome reportFailure
		if errors.As(err, &outcome) {
			return exitConflict
		}
		fmt.Fprintln(root.ErrOrStderr(), diagnostic(err))
		return exitError
	}
	return 0
}

type reportFailure struct{}

func (reportFailure) Error() string { return "report contains failures" }

func diagnostic(err error) string {
	var loadError *contract.LoadError
	if errors.As(err, &loadError) {
		return fmt.Sprintf("could not load Contract %q", loadError.Path)
	}
	return err.Error()
}

func commandMode(cmd *cobra.Command, value string) (config.ValidationMode, error) {
	mode := config.ValidationMode(value)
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
