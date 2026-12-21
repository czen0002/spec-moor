package commands

import (
	"errors"
	"fmt"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/persistence"
	"github.com/spf13/cobra"
)

func logsCommand(configDir *string) *cobra.Command {
	var options application.ListLogsOptions
	var format string
	cmd := &cobra.Command{
		Use: "logs", Short: "Read local request history", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormat(format); err != nil {
				return err
			}
			if options.Limit < 1 {
				return errors.New("--limit must be positive")
			}
			options.ConfigDir = *configDir
			entries, err := application.ListLogs(cmd.Context(), options)
			if err != nil {
				return err
			}
			if format == "json" {
				return writeJSON(cmd.OutOrStdout(), struct {
					Entries []persistence.Entry `json:"entries"`
				}{Entries: entries})
			}
			var output strings.Builder
			for _, entry := range entries {
				fmt.Fprintf(&output, "%s %s %s %d %s\n", entry.Timestamp.Format("2006-01-02T15:04:05Z07:00"),
					entry.Method, entry.Path, entry.StatusCode, entry.ValidationStatus)
				for _, violation := range entry.Violations {
					fmt.Fprintf(&output, "  %s: %s\n", violation.Direction, violation.Reason)
				}
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), output.String())
			return err
		},
	}
	cmd.Flags().BoolVar(&options.ViolationsOnly, "violations-only", false, "Show only entries with Contract Violations")
	cmd.Flags().StringVar(&options.Operation, "operation", "", "Filter by Operation anchor")
	cmd.Flags().IntVar(&options.Limit, "limit", 50, "Maximum number of entries")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	return cmd
}
