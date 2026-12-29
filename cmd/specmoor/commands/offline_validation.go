package commands

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

func validateRequestCommand(configDir *string) *cobra.Command {
	var contractPath, format string
	var skipSecurity bool
	var message messageFlags
	cmd := &cobra.Command{
		Use: "validate-request <method> <path>", Short: "Check an HTTP request against its Contract",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := offlineValidationInput(cmd, *configDir, contractPath, format)
			if err != nil {
				return err
			}
			msg, err := message.readRequest(args[0], args[1], cmd.InOrStdin())
			if err != nil {
				return err
			}
			report, err := application.CheckRequest(in, msg, skipSecurity)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), report.Warnings)
			return writeCheckReport(cmd.OutOrStdout(), format, report)
		},
	}
	message.register(cmd, true)
	cmd.Flags().StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	cmd.Flags().BoolVar(&skipSecurity, "skip-security", false, "Skip credential presence checks")
	return cmd
}

func validateResponseCommand(configDir *string) *cobra.Command {
	var contractPath, format, statusFlag string
	var message messageFlags
	cmd := &cobra.Command{
		Use: "validate-response <anchor>", Short: "Check an HTTP response against its Contract",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := offlineValidationInput(cmd, *configDir, contractPath, format)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("status") {
				return errors.New("--status is required")
			}
			status, err := strconv.Atoi(statusFlag)
			if err != nil || status < 100 || status > 599 {
				return errors.New("--status must be an HTTP status from 100 to 599")
			}
			msg, err := message.read(cmd.InOrStdin())
			if err != nil {
				return err
			}
			report, err := application.CheckResponse(in, args[0], status, msg)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), report.Warnings)
			return writeCheckReport(cmd.OutOrStdout(), format, report)
		},
	}
	message.register(cmd, false)
	cmd.Flags().StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	cmd.Flags().StringVar(&statusFlag, "status", "", "HTTP response status (required)")
	return cmd
}

func offlineValidationInput(cmd *cobra.Command, configDir, contractPath, format string) (application.Input, error) {
	if err := checkFormat(format); err != nil {
		return application.Input{}, errors.New("--format must be text or json")
	}
	return commandInput(cmd, configDir, contractPath)
}

func writeCheckReport(w io.Writer, format string, report application.CheckReport) error {
	var err error
	if format == "json" {
		err = writeJSON(w, report)
	} else {
		err = writeCheckText(w, report)
	}
	if err == nil && !report.Passed {
		return reportFailure{}
	}
	return err
}

func writeCheckText(w io.Writer, report application.CheckReport) error {
	if report.Passed {
		_, err := fmt.Fprintf(w, "Contract validation passed for Operation %s\n", report.OperationAnchor)
		return err
	}
	var out strings.Builder
	fmt.Fprint(&out, "Contract validation failed")
	if report.OperationAnchor != "" {
		fmt.Fprintf(&out, " for Operation %s", report.OperationAnchor)
	}
	fmt.Fprintf(&out, ". %s\n", report.Problem.Detail)
	for _, violation := range report.Violations {
		fmt.Fprintf(&out, "  %s", violation.Reason)
		switch {
		case violation.ParameterName != "":
			fmt.Fprintf(&out, " (%s parameter %s)", violation.ParameterLocation, violation.ParameterName)
		case violation.Pointer != nil && *violation.Pointer != "":
			fmt.Fprintf(&out, " (%s)", *violation.Pointer)
		}
		fmt.Fprintln(&out)
	}
	_, err := io.WriteString(w, out.String())
	return err
}
