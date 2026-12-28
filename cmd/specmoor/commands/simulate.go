package commands

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/runtime"
	"github.com/czen/specmoor/internal/validation"
	"github.com/spf13/cobra"
)

func simulateCommand(configDir *string) *cobra.Command {
	var contractPath, format string
	var enableIDs []string
	var message messageFlags
	cmd := &cobra.Command{
		Use: "simulate <method> <path>", Short: "Preview the HTTP response from the candidate on disk",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := offlineValidationInput(cmd, *configDir, contractPath, format)
			if err != nil {
				return err
			}
			var enableID string
			if len(enableIDs) > 0 {
				switch {
				case len(enableIDs) > 1:
					return errors.New("--enable-rule may only be specified once")
				case strings.TrimSpace(enableIDs[0]) == "":
					return errors.New("--enable-rule requires a Rule ID")
				case in.ContractPath != "":
					return errors.New("--enable-rule requires a Service")
				}
				enableID = enableIDs[0]
			}
			msg, err := message.readRequest(args[0], args[1], cmd.InOrStdin())
			if err != nil {
				return err
			}
			result, err := application.Simulate(in, msg, enableID)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), result.Warnings)
			recon := result.Reconciliation
			out := cmd.OutOrStdout()
			if !recon.Passed() {
				if format == "json" {
					err = writeJSON(out, recon)
				} else {
					err = writeReconciliation(out, *recon)
				}
				if err != nil {
					return err
				}
				return reportFailure{}
			}
			if len(recon.OrphanedRules)+len(recon.Violations)+len(recon.MigrationHints) > 0 {
				if err := writeReconciliation(cmd.ErrOrStderr(), *recon); err != nil {
					return err
				}
			}
			return writeSimulation(out, format, result)
		},
	}
	message.register(cmd, true)
	cmd.Flags().StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	cmd.Flags().StringArrayVar(&enableIDs, "enable-rule", nil, "Temporarily enable one disabled Rule")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	return cmd
}

type simulationReport struct {
	OperationAnchor string                     `json:"operationAnchor,omitempty"`
	EnabledRuleID   string                     `json:"enabledRuleId,omitempty"`
	RuleID          string                     `json:"ruleId,omitempty"`
	Source          string                     `json:"source"`
	InboundMode     application.ValidationMode `json:"inboundMode,omitempty"`
	InboundOutcome  string                     `json:"inboundOutcome"`
	OutboundMode    application.ValidationMode `json:"outboundMode,omitempty"`
	OutboundOutcome string                     `json:"outboundOutcome"`
	Violations      []validation.Violation     `json:"violations"`
	Status          int                        `json:"status"`
	Headers         http.Header                `json:"headers"`
	Body            any                        `json:"body"`
	BodyEncoding    string                     `json:"bodyEncoding,omitempty"`
}

func validationOutcome(mode application.ValidationMode, direction string, response runtime.Response) string {
	if mode == "" || mode == "disabled" {
		return "bypassed"
	}
	// A validator can fail before producing any findings. Once outbound
	// validation has started, a Problem means the response was rejected.
	if direction == validation.OutboundDirection && response.Problem != nil {
		return "failed"
	}
	for _, v := range response.Violations {
		if v.Direction == direction {
			if mode == "warning" {
				return "warned"
			}
			return "failed"
		}
	}
	return "passed"
}

func writeSimulation(out io.Writer, format string, sim application.Simulation) error {
	r := sim.Response
	body, encoding := reportBody(r.Headers.Get("Content-Type"), r.Body)
	findings := r.Violations
	if findings == nil {
		findings = []validation.Violation{}
	}
	report := simulationReport{
		OperationAnchor: sim.OperationAnchor, EnabledRuleID: sim.EnabledRuleID, RuleID: sim.RuleID, Source: sim.Source,
		InboundMode: r.InboundMode, OutboundMode: r.OutboundMode, InboundOutcome: validationOutcome(r.InboundMode, validation.InboundDirection, r),
		OutboundOutcome: validationOutcome(r.OutboundMode, validation.OutboundDirection, r), Violations: findings,
		Status: r.Status, Headers: r.Headers, Body: body, BodyEncoding: encoding,
	}
	if format == "json" {
		return writeJSON(out, report)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "HTTP %d (%s)\n", report.Status, report.Source)
	if report.OperationAnchor != "" {
		fmt.Fprintln(&text, "Operation:", report.OperationAnchor)
	}
	if report.EnabledRuleID != "" {
		fmt.Fprintln(&text, "Temporarily enabled Rule:", report.EnabledRuleID)
	}
	if report.RuleID != "" {
		fmt.Fprintln(&text, "Winning Rule:", report.RuleID)
	}
	fmt.Fprintf(&text, "Inbound: %s %s\nOutbound: %s %s\n", report.InboundMode, report.InboundOutcome, report.OutboundMode, report.OutboundOutcome)
	for _, v := range findings {
		fmt.Fprintf(&text, "%s: %s\n", v.Direction, v.Reason)
	}
	for _, k := range slices.Sorted(maps.Keys(report.Headers)) {
		for _, v := range report.Headers[k] {
			fmt.Fprintf(&text, "%s: %s\n", k, v)
		}
	}
	if body != nil {
		if encoding != "" {
			fmt.Fprintln(&text, "Body encoding:", encoding)
		}
		fmt.Fprintf(&text, "\n%s\n", body)
	}
	_, err := io.WriteString(out, text.String())
	return err
}
