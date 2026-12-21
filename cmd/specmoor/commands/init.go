package commands

import (
	"fmt"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func initCommand(configDir *string) *cobra.Command {
	var path string
	var force bool
	cmd := &cobra.Command{
		Use: "init", Short: "Initialize a Service from a Contract", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := application.Init(*configDir, path, force); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "Initialized Service configuration")
			return err
		},
	}
	cmd.Flags().StringVar(&path, "contract", "", "Path to the Contract")
	cmd.Flags().BoolVar(&force, "force", false, "Replace existing service.yaml")
	return cmd
}
