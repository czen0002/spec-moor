package generator

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
)

const (
	SchemaResponse Source = "schema"
	EmptyResponse  Source = "empty"
)

// GenerationFailure indicates that a valid response could not be produced for
// the selected Operation and options.
type GenerationFailure struct {
	detail     string
	violations []validation.Violation
}

func (e *GenerationFailure) Error() string {
	var message strings.Builder
	message.WriteString(e.detail)
	for _, violation := range e.violations {
		fmt.Fprintf(&message, "\n  %s", violation.Reason)
		if violation.ParameterLocation == "header" && violation.ParameterName != "" {
			fmt.Fprintf(&message, " (%q)", violation.ParameterName)
		}
	}
	return message.String()
}

// Generate selects one response and validates it strictly before returning
// bytes. A status of zero selects the default response.
func (g *Generator) Generate(op *contract.Operation, status int, source string) (Result, []string, error) {
	if source == "" {
		source = "auto"
	}
	if source != "auto" && source != "schema" && source != "example" {
		return Result{}, nil, errors.New("generation source must be auto, schema or example")
	}
	selection, err := generationResponse(op, status)
	if err != nil {
		return Result{}, nil, err
	}
	representation := validation.NegotiateResponse(op, selection, nil, config.Strict, nil)
	target := Target{Operation: op, Status: selection.Status, MediaType: representation.MediaType}
	headers := target.responseHeaders()
	result := Result{OutboundMode: config.Strict}

	var warnings []string
	var example responseAttempt
	if target.MediaType != "" && (source == "example" || source == "auto" && !g.config.IgnoreExamples) {
		body, present := g.content.Examples(target).defaultExample(true)
		if present {
			example.validated = body != nil
			example.violations, err = g.validateExample(target, headers, body)
			switch {
			case err != nil:
				return Result{}, nil, fmt.Errorf("response validation failed: %w", err)
			case len(example.violations) == 0:
				result.Source = ExampleResponse
				return result.serve(target, headers, body, Preference{}), nil, nil
			case source == "example":
				return Result{}, nil, g.generationFailure(target, headers, "The response example does not satisfy the Contract.", example)
			default:
				warnings = []string{"warning: the response example does not satisfy the Contract. Generating from the schema."}
			}
		}
	}
	if source == "example" {
		return Result{}, nil, &GenerationFailure{detail: "The selected response has no example."}
	}

	trial, err := g.synthesize(target, headers, true)
	if errors.Is(err, ErrUnsupportedMedia) || errors.Is(err, errCandidatesExhausted) {
		problem := validation.GenerationFailureProblem(op, nil)
		if errors.Is(err, ErrUnsupportedMedia) {
			problem = validation.UnsupportedResponseMediaProblem(op)
		}
		if !trial.validated {
			trial = example
		}
		return Result{}, warnings, g.generationFailure(target, headers, problem.Detail, trial)
	}
	if err != nil {
		return Result{}, warnings, fmt.Errorf("response validation failed: %w", err)
	}
	result.Source = SchemaResponse
	if target.MediaType == "" {
		result.Source = EmptyResponse
	}
	return result.serve(target, headers, trial.body, Preference{}), warnings, nil
}

func (g *Generator) generationFailure(target Target, headers http.Header, detail string, attempt responseAttempt) error {
	if !attempt.validated {
		metadata, err := g.validator.ValidateResponseMetadata(target.Operation, target.Status, headers)
		if err != nil {
			return fmt.Errorf("response validation failed: %w", err)
		}
		attempt.violations = append(attempt.violations, metadata...)
	}
	return &GenerationFailure{detail: detail, violations: attempt.violations}
}

func (g *Generator) validateExample(target Target, headers http.Header, body []byte) ([]validation.Violation, error) {
	if body == nil {
		return []validation.Violation{{
			Kind:      validation.BodyViolation,
			Direction: validation.OutboundDirection,
			Reason:    "The response example cannot be encoded for the selected media type.",
		}}, nil
	}
	target.setContentLength(headers, body)
	return g.validator.ValidateResponse(target.Operation, target.Status, headers, body)
}

func generationResponse(op *contract.Operation, status int) (contract.ResponseSelection, error) {
	if status == 0 {
		if selection, ok := op.SelectResponse(0, 0); ok {
			return selection, nil
		}
		return contract.ResponseSelection{}, &GenerationFailure{detail: "The Operation has no automatically selectable response status."}
	}
	if status < 200 || status > 599 {
		return contract.ResponseSelection{}, errors.New("generation status must be an HTTP status from 200 to 599")
	}
	declaration := op.ResponseDeclaration(status)
	if declaration.Key == "" {
		return contract.ResponseSelection{}, &GenerationFailure{detail: fmt.Sprintf("Response status %d is undeclared for the Operation.", status)}
	}
	return contract.ResponseSelection{Status: status, Declaration: declaration}, nil
}
