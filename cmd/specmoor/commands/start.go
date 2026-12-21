package commands

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func startCommand(configDir *string) *cobra.Command {
	var host, modeFlag string
	var port int
	var seed int64
	var ignoreExamples, watch bool
	cmd := &cobra.Command{
		Use: "start", Short: "Serve a Service", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			mode, err := commandMode(cmd, modeFlag)
			if err != nil {
				return err
			}
			options := application.StartOptions{
				ConfigDir: *configDir, Mode: mode, Watch: &watch,
				Host: flagOverride(cmd, "host", &host), Port: flagOverride(cmd, "port", &port),
				Seed: flagOverride(cmd, "seed", &seed), IgnoreExamples: flagOverride(cmd, "ignore-examples", &ignoreExamples),
			}
			stderr := cmd.ErrOrStderr()
			var events sync.Mutex
			err = application.Start(cmd.Context(), options, func(event application.Event) {
				events.Lock()
				defer events.Unlock()
				writeJSON(stderr, event)
			})
			var conflict *application.ReconciliationConflictError
			if errors.As(err, &conflict) {
				fmt.Fprintln(stderr, conflict)
				return reportFailure{}
			}
			if errors.Is(err, context.Canceled) && cmd.Context().Err() != nil {
				return nil
			}
			return err
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&host, "host", "", "Override the listener host")
	flags.IntVar(&port, "port", 0, "Override the listener port (0 picks an available port)")
	flags.Int64Var(&seed, "seed", 0, "Override the generation seed")
	flags.StringVar(&modeFlag, "mode", "", "Override the Service validation mode")
	flags.BoolVar(&ignoreExamples, "ignore-examples", false, "Override whether generation ignores examples")
	flags.BoolVar(&watch, "watch", true, "Reload when Service inputs change")
	return cmd
}

func flagOverride[T any](cmd *cobra.Command, flag string, value *T) *T {
	if cmd.Flags().Changed(flag) {
		return value
	}
	return nil
}
