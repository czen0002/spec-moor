package commands

import (
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

type generationReport struct {
	OperationAnchor string `json:"operationAnchor"`
	Status          int    `json:"status"`
	ContentType     string `json:"contentType"`
	Source          string `json:"source"`
	Body            any    `json:"body"`
	BodyEncoding    string `json:"bodyEncoding,omitempty"`
	Seed            *int64 `json:"seed,omitempty"`
}

func generateCommand(configDir *string) *cobra.Command {
	var contractPath, format, statusFlag string
	var options application.GenerationOptions
	var seed int64
	cmd := &cobra.Command{
		Use: "generate <anchor>", Short: "Generate one strictly validated response",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "raw" && format != "json" {
				return errors.New("--format must be raw or json")
			}
			if options.Source != "auto" && options.Source != "schema" && options.Source != "example" {
				return errors.New("--source must be auto, schema or example")
			}
			if cmd.Flags().Changed("status") {
				status, err := strconv.Atoi(statusFlag)
				if err != nil || status < 200 || status > 599 {
					return errors.New("--status must be an HTTP status from 200 to 599")
				}
				options.Status = status
			}
			in, err := commandInput(cmd, *configDir, contractPath)
			if err != nil {
				return err
			}
			options.Anchor = args[0]
			options.Seed = flagOverride(cmd, "seed", &seed)
			result, err := application.Generate(in, options)
			stderr := cmd.ErrOrStderr()
			printWarnings(stderr, result.Warnings)
			var failure *application.GenerationFailure
			if errors.As(err, &failure) {
				fmt.Fprintln(stderr, failure)
				return reportFailure{}
			}
			if err != nil {
				return err
			}
			return writeGeneration(cmd.OutOrStdout(), format, result)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	flags.StringVar(&statusFlag, "status", "", "HTTP response status (default: select automatically)")
	flags.StringVar(&options.Source, "source", "auto", "Response source (auto, schema or example)")
	flags.Int64Var(&seed, "seed", 0, "Override the generation seed")
	flags.StringVar(&format, "format", "raw", "Output format (raw or json)")
	return cmd
}

func writeGeneration(out io.Writer, format string, result application.Generated) error {
	if format == "raw" {
		if len(result.Body) == 0 {
			return nil
		}
		n, err := out.Write(result.Body)
		if err == nil && n != len(result.Body) {
			return io.ErrShortWrite
		}
		return err
	}
	body, encoding := reportBody(result.ContentType, result.Body)
	return writeJSON(out, generationReport{
		OperationAnchor: result.OperationAnchor,
		Status:          result.Status,
		ContentType:     result.ContentType,
		Source:          result.Source,
		Body:            body,
		BodyEncoding:    encoding,
		Seed:            result.Seed,
	})
}
