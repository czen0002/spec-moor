package application

import (
	"net/http"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/runtime"
)

// ResponseResult includes the selected Rule or fallback response and any honored preferences.
type ResponseResult struct {
	RuleResult
	FallbackSource    generator.Source
	AppliedPreference generator.Preference
}

// EvaluateResponse evaluates the request and any matching Rule before choosing
// a Contract fallback. The runtime supplies the parsed response preferences.
func (s *Service) EvaluateResponse(request *http.Request, body []byte, cliMode config.ValidationMode, preferred generator.Preference) ResponseResult {
	match := s.Contract.MatchRequest(request.Method, request.URL.EscapedPath())
	return s.evaluateMatchedResponse(request, match, body, cliMode, preferred)
}

func (s *Service) evaluateMatchedResponse(request *http.Request, match contract.RequestMatch, body []byte, cliMode config.ValidationMode, preferred generator.Preference) ResponseResult {
	result := ResponseResult{RuleResult: s.evaluateMatchedRule(request, match, body, cliMode)}
	if result.Err != nil || result.Status != 0 {
		return result
	}
	fallback := s.generator.Respond(result.Match.Operation, request.Header.Values("Accept"), result.InboundMode, preferred)
	result.Status, result.Headers, result.Body, result.Err = fallback.Status, fallback.Headers, fallback.Body, fallback.Err
	result.Problem, result.OutboundMode = fallback.Problem, fallback.OutboundMode
	result.Violations = append(result.Violations, fallback.Violations...)
	result.FallbackSource, result.AppliedPreference = fallback.Source, fallback.AppliedPreference
	return result
}

// EffectiveGenerationSeed returns the seed used for fallback synthesis.
func (s *Service) EffectiveGenerationSeed() int64 { return s.generator.Seed() }

func (result ResponseResult) runtimeResponse() runtime.Response {
	source := string(result.FallbackSource)
	if result.RuleID != "" {
		source = "rule"
	}
	return runtime.Response{
		Status: result.Status, Headers: result.Headers, Body: result.Body, Problem: result.Problem, Err: result.Err,
		RuleID: result.RuleID, Source: source, InboundMode: result.InboundMode, OutboundMode: result.OutboundMode, Violations: result.Violations,
	}
}
