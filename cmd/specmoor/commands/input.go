package commands

import (
	"errors"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func commandInput(cmd *cobra.Command, configDir, contractPath string) (application.Input, error) {
	configSet := cmd.Flags().Changed("config")
	contractSet := cmd.Flags().Changed("contract")
	switch {
	case configSet && contractSet:
		return application.Input{}, errors.New("--config and --contract cannot be used together")
	case configSet && strings.TrimSpace(configDir) == "":
		return application.Input{}, errors.New("--config requires a directory")
	case contractSet && strings.TrimSpace(contractPath) == "":
		return application.Input{}, errors.New("--contract requires a file path")
	default:
		return application.Input{ConfigDir: configDir, ContractPath: contractPath}, nil
	}
}
