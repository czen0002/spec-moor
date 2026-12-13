package validation

import (
	"net/http"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
)

// OutboundResult carries the policy decision for a Rule or example response.
type OutboundResult struct {
	Mode           config.ValidationMode
	Violations     []Violation
	Problem        *Problem
	ProblemHeaders http.Header
	Err            error `json:"-"`
}

// Outbound applies enforcement after a Rule or example response is prepared.
func Outbound(validator ResponseValidator, op *contract.Operation, status int, headers http.Header, body []byte, mode config.ValidationMode) OutboundResult {
	result := OutboundResult{Mode: mode}
	if mode == config.Disabled {
		return result
	}
	result.Violations, result.Err = validator.ValidateResponse(op, status, headers, body)
	if result.Err != nil || mode != config.Strict || len(result.Violations) == 0 {
		return result
	}
	const slug = "response-contract-violation"
	result.Problem = newProblem(http.StatusInternalServerError, slug,
		"The response does not satisfy the Operation's Contract.", op, result.Violations)
	result.ProblemHeaders = make(http.Header)
	result.ProblemHeaders.Set("Content-Type", ProblemMediaType)
	result.ProblemHeaders.Set("X-SpecMoor-Error", slug)
	return result
}
