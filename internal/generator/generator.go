package generator

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
)

// ErrUnsupportedMedia identifies a representation the renderer cannot synthesize.
var ErrUnsupportedMedia = errors.New("unsupported response media type for synthesis")

// Preference contains the supported values parsed from the request's Prefer header.
type Preference struct {
	Code    int
	Example string
}

func setAppliedHeader(headers http.Header, code int, exampleWord string) {
	var applied []string
	if code != 0 {
		applied = append(applied, "code="+strconv.Itoa(code))
	}
	if exampleWord != "" {
		applied = append(applied, "example="+exampleWord)
	}
	if len(applied) != 0 {
		headers.Set("Preference-Applied", strings.Join(applied, ", "))
	}
}

type Source string

const (
	ExampleResponse   Source = "example"
	GeneratedResponse Source = "generated"
)

type Result struct {
	Source            Source
	Status            int
	Headers           http.Header
	Body              []byte
	AppliedPreference Preference
	OutboundMode      config.ValidationMode
	Violations        []validation.Violation
	Problem           *validation.Problem
	Err               error
}

type Generator struct {
	content   responseContent
	validator validation.ResponseValidator
	config    config.Generation
}

func New(settings config.Generation, content responseContent, validator validation.ResponseValidator) Generator {
	if settings.Seed == 0 {
		settings.Seed = processSeed
	}
	return Generator{content: content, validator: validator, config: settings}
}

// Seed returns the effective base seed for this Snapshot.
func (g Generator) Seed() int64 { return g.config.Seed }

// Respond selects and validates the fallback for an Operation with no matching Rule.
// The mode controls Accept and outbound enforcement for examples.
func (g Generator) Respond(op *contract.Operation, accept []string, mode config.ValidationMode, preferred Preference) Result {
	var result Result
	selection, ok := op.SelectResponse(0, preferred.Code)
	if !ok {
		return result.reject(validation.GenerationFailureProblem(op, nil))
	}
	representation := validation.NegotiateResponse(op, selection, accept, mode, nil)
	result.Violations = representation.Violations
	result.Err = representation.Err
	if result.Err != nil {
		return result
	}
	if representation.Problem != nil {
		return result.reject(representation.Problem)
	}
	target := Target{Operation: op, Status: selection.Status, MediaType: representation.MediaType}
	headers := make(http.Header)
	if target.MediaType != "" {
		headers.Set("Content-Type", target.MediaType)
	}
	var applied Preference
	if preferred.Code == selection.Status && selection.Declaration.Key != "default" {
		applied.Code = preferred.Code
	}
	var examples Examples
	if target.MediaType != "" && !g.config.IgnoreExamples {
		examples = g.content.Examples(target)
		exampleWord := validation.FormatHeaderWord(preferred.Example)
		if body := examples.Named[preferred.Example]; exampleWord != "" && body != nil {
			body = bytes.Clone(body)
			named := Preference{Code: applied.Code, Example: preferred.Example}
			namedHeaders := headers.Clone()
			setAppliedHeader(namedHeaders, named.Code, exampleWord)
			target.setContentLength(namedHeaders, body)
			// Eligibility is independent of the enforcement mode for ordinary examples.
			findings, err := g.validator.ValidateResponse(target.Operation, target.Status, namedHeaders, body)
			if err != nil || len(findings) == 0 {
				result.Source, result.OutboundMode, result.Err = ExampleResponse, mode, err
				if err != nil {
					return result
				}
				return result.serve(target, namedHeaders, body, named)
			}
		}
	}
	setAppliedHeader(headers, applied.Code, "")
	if body := examples.defaultBody(); body != nil {
		return g.example(result, target, headers, body, mode, applied)
	}
	return g.generate(result, target, headers, applied)
}

func (g Generator) example(result Result, target Target, headers http.Header, body []byte, mode config.ValidationMode, applied Preference) Result {
	target.setContentLength(headers, body)
	outbound := validation.Outbound(g.validator, target.Operation, target.Status, headers, body, mode)
	result.Source, result.OutboundMode, result.Err = ExampleResponse, outbound.Mode, outbound.Err
	result.Violations = append(result.Violations, outbound.Violations...)
	switch {
	case outbound.Err != nil:
	case outbound.Problem != nil:
		result.Status, result.Problem, result.Headers = outbound.Problem.Status, outbound.Problem, outbound.ProblemHeaders
	default:
		return result.serve(target, headers, body, applied)
	}
	return result
}

func (g Generator) generate(result Result, target Target, headers http.Header, applied Preference) Result {
	result.Source = GeneratedResponse
	var finalViolations []validation.Violation
	for attempt := 0; attempt <= g.config.MaxRetries; attempt++ {
		var candidate []byte
		if target.MediaType != "" {
			candidate, result.Err = g.content.Render(target, attemptSeed(g.config.Seed, target, attempt))
			if errors.Is(result.Err, ErrUnsupportedMedia) {
				return result.reject(validation.UnsupportedResponseMediaProblem(target.Operation))
			}
			if result.Err != nil {
				continue
			}
		}
		target.setContentLength(headers, candidate)
		result.OutboundMode = config.Strict
		finalViolations, result.Err = g.validator.ValidateResponse(target.Operation, target.Status, headers, candidate)
		if result.Err == nil && len(finalViolations) == 0 {
			return result.serve(target, headers, candidate, applied)
		}
	}
	result.Violations = append(result.Violations, finalViolations...)
	return result.reject(validation.GenerationFailureProblem(target.Operation, finalViolations))
}

func (t Target) setContentLength(headers http.Header, body []byte) {
	switch {
	case t.Status == http.StatusResetContent:
		headers.Set("Content-Length", "0")
	case t.Operation.ResponseAllowsBody(t.Status):
		headers.Set("Content-Length", strconv.Itoa(len(body)))
	}
}

func (r Result) serve(target Target, headers http.Header, body []byte, applied Preference) Result {
	r.Status, r.Headers, r.Body, r.AppliedPreference = target.Status, headers, body, applied
	return r
}

func (r Result) reject(problem *validation.Problem) Result {
	r.Status, r.Problem, r.Err = problem.Status, problem, nil
	r.Headers = http.Header{"Content-Type": {validation.ProblemMediaType}}
	return r
}
