package application

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/rules"
	"github.com/czen/specmoor/internal/validation"
)

// RuleResult carries the outcome of evaluating a request against the Service's
// Rules. A zero Status with no Err means no Rule matched and response selection
// can continue. A Problem takes the place of response bytes on rejection.
type RuleResult struct {
	Match        contract.RequestMatch
	RuleID       string
	Source       rules.ResponseSource
	Status       int
	Headers      http.Header
	Body         []byte
	InboundMode  config.ValidationMode
	OutboundMode config.ValidationMode
	Violations   []validation.Violation
	Problem      *validation.Problem
	Err          error `json:"-"`
}

// EvaluateRule runs inbound policy, selects a Rule, negotiates its representation,
// and applies outbound policy to the rendered response. The caller supplies the
// buffered request body, which is shared by validation, matching, and rendering.
func (s *Service) EvaluateRule(request *http.Request, body []byte, cliMode config.ValidationMode) RuleResult {
	match := s.Contract.MatchRequest(request.Method, request.URL.EscapedPath())
	return s.evaluateMatchedRule(request, match, body, cliMode)
}

func (s *Service) evaluateMatchedRule(request *http.Request, match contract.RequestMatch, body []byte, cliMode config.ValidationMode) RuleResult {
	replay := request.Clone(request.Context())
	replay.Body, replay.GetBody, replay.ContentLength = http.NoBody, nil, int64(len(body))
	if len(body) != 0 {
		replay.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		replay.Body, _ = replay.GetBody()
	}
	inbound := validation.InboundMatched(match, s.validator, replay, s.OperationModes, cliMode, s.Config.Validation)
	result := RuleResult{Match: inbound.Match, InboundMode: inbound.Mode, Violations: inbound.Violations, Err: inbound.Err}
	if inbound.Err != nil {
		return result
	}
	if inbound.Problem != nil {
		result.reject(inbound.Problem)
		if inbound.Problem.Status == http.StatusMethodNotAllowed {
			result.Headers.Set("Allow", strings.Join(inbound.Match.Allow, ", "))
		}
		return result
	}

	input := rules.NewRequest(request, body)
	rule := s.ruleEngine.Match(inbound.Match, input)
	if rule == nil {
		return result
	}
	result.RuleID, result.Source = rule.ID(), rule.Source()
	op := inbound.Match.Operation
	selection, _ := op.SelectResponse(rule.Status(), 0)
	representation := validation.NegotiateResponse(op, selection, input.Headers("Accept"), inbound.Mode,
		&validation.RuleRepresentation{HasBody: rule.HasBody(), MediaType: rule.MediaType()})
	result.Violations = append(result.Violations, representation.Violations...)
	if representation.Err != nil {
		result.Err = representation.Err
		return result
	}
	if representation.Problem != nil {
		result.reject(representation.Problem)
		return result
	}

	headers, payload, err := rule.Render(input, representation.MediaType)
	if errors.Is(err, rules.ErrTemplateRender) {
		result.reject(validation.TemplateRenderProblem(op))
		return result
	}
	if err != nil {
		result.Err = err
		return result
	}

	outbound := s.CheckResponse(op, selection.Status, headers, payload, cliMode, rule.ValidationMode())
	result.OutboundMode, result.Err = outbound.Mode, outbound.Err
	result.Violations = append(result.Violations, outbound.Violations...)
	switch {
	case outbound.Err != nil:
		return result
	case outbound.Problem != nil:
		result.Status, result.Problem, result.Headers = outbound.Problem.Status, outbound.Problem, outbound.ProblemHeaders
	default:
		result.Status, result.Headers, result.Body = selection.Status, headers, payload
	}
	return result
}

func (r *RuleResult) reject(problem *validation.Problem) {
	r.Status, r.Problem = problem.Status, problem
	r.Headers = http.Header{"Content-Type": {validation.ProblemMediaType}}
}
