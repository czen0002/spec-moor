package commands

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/contract"
	"github.com/spf13/cobra"
)

func operationsCommand(configDir *string) *cobra.Command {
	var contractPath, format string
	cmd := &cobra.Command{
		Use: "operations", Short: "List Operations in a Contract", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormat(format); err != nil {
				return err
			}
			in, err := commandInput(cmd, *configDir, contractPath)
			if err != nil {
				return err
			}
			summaries, warnings, err := application.Operations(in)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)
			out := cmd.OutOrStdout()
			standalone := in.ContractPath != ""
			if format == "json" {
				items := make([]operationJSON, 0, len(summaries))
				for _, summary := range summaries {
					items = append(items, projectOperation(summary, standalone))
				}
				return writeJSON(out, struct {
					Operations []operationJSON `json:"operations"`
				}{items})
			}
			return writeOperations(out, summaries, standalone)
		},
	}
	cmd.Flags().StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	return cmd
}

func inspectCommand(configDir *string) *cobra.Command {
	var contractPath, format string
	cmd := &cobra.Command{
		Use: "inspect <anchor>", Short: "Show an Operation's Contract summary", Args: cobra.ExactArgs(1),
		Example: "  specmoor inspect createBooking\n  specmoor inspect 'POST /bookings' --contract openapi/api.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormat(format); err != nil {
				return err
			}
			in, err := commandInput(cmd, *configDir, contractPath)
			if err != nil {
				return err
			}
			summary, warnings, err := application.Inspect(in, args[0])
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)
			out := cmd.OutOrStdout()
			standalone := in.ContractPath != ""
			if format == "json" {
				return writeJSON(out, projectInspection(summary, standalone))
			}
			return writeInspection(out, summary, standalone)
		},
	}
	cmd.Flags().StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	cmd.Flags().StringVar(&format, "format", "text", "Output format (text or json)")
	return cmd
}

type operationJSON struct {
	Anchor string `json:"anchor"`
	ID     string `json:"id,omitempty"`
	Method string `json:"method"`
	Path   string `json:"path"`
	// The outer pointer omits standalone counts. The inner pointer encodes unavailable counts as null.
	RuleCount **int `json:"ruleCount,omitempty"`
}

func projectOperation(summary application.OperationSummary, standalone bool) operationJSON {
	result := operationJSON{Anchor: summary.Anchor, ID: summary.ID, Method: summary.Method, Path: summary.Path}
	if !standalone {
		result.RuleCount = &summary.RuleCount
	}
	return result
}

type securitySchemeJSON struct {
	Type   string `json:"type"`
	Scheme string `json:"scheme,omitempty"`
	In     string `json:"in,omitempty"`
	Name   string `json:"name,omitempty"`
}

type inspectionJSON struct {
	operationJSON
	Security          [][]securitySchemeJSON `json:"security"`
	RequestMediaTypes []string               `json:"requestMediaTypes"`
	ResponseKeys      []string               `json:"responseKeys"`
}

func projectInspection(summary application.OperationSummary, standalone bool) inspectionJSON {
	security := make([][]securitySchemeJSON, len(summary.Security))
	for i, alternative := range summary.Security {
		security[i] = make([]securitySchemeJSON, len(alternative))
		for j, scheme := range alternative {
			security[i][j] = securitySchemeJSON(scheme)
		}
	}
	return inspectionJSON{
		operationJSON:     projectOperation(summary, standalone),
		Security:          security,
		RequestMediaTypes: append([]string{}, summary.RequestMediaTypes...),
		ResponseKeys:      append([]string{}, summary.ResponseKeys...),
	}
}

func writeOperations(w io.Writer, summaries []application.OperationSummary, standalone bool) error {
	if len(summaries) == 0 {
		_, err := fmt.Fprintln(w, "No Operations found")
		return err
	}
	var output strings.Builder
	table := tabwriter.NewWriter(&output, 0, 4, 2, ' ', 0)
	fmt.Fprint(table, "METHOD\tPATH\tID\tANCHOR")
	if !standalone {
		fmt.Fprint(table, "\tRULES")
	}
	fmt.Fprintln(table)
	for _, summary := range summaries {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s", summary.Method, summary.Path, summary.ID, summary.Anchor)
		if !standalone {
			fmt.Fprintf(table, "\t%s", displayRuleCount(summary.RuleCount))
		}
		fmt.Fprintln(table)
	}
	table.Flush()
	_, err := io.WriteString(w, output.String())
	return err
}

func writeInspection(w io.Writer, summary application.OperationSummary, standalone bool) error {
	var output strings.Builder
	table := tabwriter.NewWriter(&output, 0, 4, 2, ' ', 0)
	if summary.ID != "" {
		fmt.Fprintf(table, "Operation ID\t%s\n", summary.ID)
	}
	fmt.Fprintf(table, "Method\t%s\nPath\t%s\nAnchor\t%s\n", summary.Method, summary.Path, summary.Anchor)
	fmt.Fprintf(table, "Security\t%s\nRequest body\t%s\nResponses\t%s\n",
		displaySecurity(summary.Security), displayList(summary.RequestMediaTypes, ", "), displayList(summary.ResponseKeys, ", "))
	if !standalone {
		fmt.Fprintf(table, "Rules\t%s\n", displayRuleCount(summary.RuleCount))
	}
	table.Flush()
	_, err := io.WriteString(w, output.String())
	return err
}

func displayRuleCount(count *int) string {
	if count == nil {
		return "unavailable"
	}
	return strconv.Itoa(*count)
}

func displaySecurity(alternatives [][]contract.SecurityScheme) string {
	groups := make([]string, 0, len(alternatives))
	for _, alternative := range alternatives {
		schemes := make([]string, 0, len(alternative))
		for _, scheme := range alternative {
			switch scheme.Type {
			case "apiKey":
				schemes = append(schemes, fmt.Sprintf("API key (%s) %s", scheme.In, scheme.Name))
			case "http":
				schemes = append(schemes, "HTTP "+scheme.Scheme)
			case "":
				schemes = append(schemes, "unknown scheme")
			default:
				schemes = append(schemes, scheme.Type)
			}
		}
		groups = append(groups, displayList(schemes, " AND "))
	}
	return displayList(groups, " OR ")
}

func displayList(values []string, separator string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, separator)
}
