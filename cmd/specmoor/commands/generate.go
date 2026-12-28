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
	var contractPath, format string
	var generation generationFlags
	cmd := &cobra.Command{
		Use: "generate <anchor>", Short: "Generate one strictly validated response",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "raw" && format != "json" {
				return errors.New("--format must be raw or json")
			}
			options, err := generation.options(cmd, args[0])
			if err != nil {
				return err
			}
			in, err := commandInput(cmd, *configDir, contractPath)
			if err != nil {
				return err
			}
			result, err := application.Generate(in, options)
			if err := generationResult(cmd.ErrOrStderr(), result.Warnings, err); err != nil {
				return err
			}
			return writeGeneration(cmd.OutOrStdout(), format, result)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&contractPath, "contract", "", "Select a standalone Contract file")
	generation.register(cmd)
	flags.StringVar(&format, "format", "raw", "Output format (raw or json)")
	return cmd
}

type generationFlags struct {
	status, source string
	seed           int64
}

func (f *generationFlags) register(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&f.status, "status", "", "HTTP response status (default: select automatically)")
	flags.StringVar(&f.source, "source", "auto", "Response source (auto, schema or example)")
	flags.Int64Var(&f.seed, "seed", 0, "Override the generation seed")
}

func (f *generationFlags) options(cmd *cobra.Command, anchor string) (application.GenerationOptions, error) {
	options := application.GenerationOptions{Anchor: anchor, Source: f.source, Seed: flagOverride(cmd, "seed", &f.seed)}
	if f.source != "auto" && f.source != "schema" && f.source != "example" {
		return options, errors.New("--source must be auto, schema or example")
	}
	if cmd.Flags().Changed("status") {
		status, err := strconv.Atoi(f.status)
		if err != nil || status < 200 || status > 599 {
			return options, errors.New("--status must be an HTTP status from 200 to 599")
		}
		options.Status = status
	}
	return options, nil
}

func generationResult(stderr io.Writer, warnings []string, err error) error {
	printWarnings(stderr, warnings)
	var failure *application.GenerationFailure
	if errors.As(err, &failure) || errors.Is(err, application.ErrUnrepresentableResponse) {
		fmt.Fprintln(stderr, err)
		return reportFailure{}
	}
	return err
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
