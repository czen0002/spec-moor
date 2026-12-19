package validation

import (
	"net/http"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
)

// RequestValidator checks the selected Operation's request parameters and body.
type RequestValidator interface {
	ValidateRequest(match contract.RequestMatch, request *http.Request) []Violation
}

// InboundResult carries the Operation match, safe findings and any rejection or cancellation.
type InboundResult struct {
	Match      contract.RequestMatch
	Mode       config.ValidationMode
	Violations []Violation
	Problem    *Problem
	Err        error `json:"-"`
}

func Inbound(c *contract.Contract, validator RequestValidator, request *http.Request, operationModes map[string]config.ValidationMode, cliMode config.ValidationMode, service config.Validation) InboundResult {
	return InboundMatched(c.MatchRequest(request.Method, request.URL.EscapedPath()), validator, request, operationModes, cliMode, service)
}

// InboundMatched applies policy using the Operation match computed before reading the body.
func InboundMatched(match contract.RequestMatch, validator RequestValidator, request *http.Request, operationModes map[string]config.ValidationMode, cliMode config.ValidationMode, service config.Validation) InboundResult {
	ctx := request.Context()
	if err := ctx.Err(); err != nil {
		return InboundResult{Err: err}
	}
	result := InboundResult{Match: match}
	op := match.Operation
	if op == nil {
		status := http.StatusNotFound
		if match.PathMatched {
			status = http.StatusMethodNotAllowed
		}
		result.Problem = requestProblem(status, nil, nil)
		return result
	}

	result.Mode = EffectiveMode(operationModes[op.Anchor()], cliMode, service.Mode)
	if result.Mode == config.Disabled {
		return result
	}
	if service.Security == "presence" && !hasCredentials(request, op.Security()) {
		result.Violations = append(result.Violations, Violation{
			Kind: CredentialViolation, Direction: InboundDirection, Reason: "Required credentials are missing.",
		})
	}
	findings := validator.ValidateRequest(match, request)
	if err := ctx.Err(); err != nil {
		return InboundResult{Match: match, Mode: result.Mode, Err: err}
	}
	result.Violations = append(result.Violations, findings...)
	if result.Mode == config.Strict && len(result.Violations) > 0 {
		status := http.StatusBadRequest
		for _, violation := range result.Violations {
			switch violation.Kind {
			case CredentialViolation:
				status = http.StatusUnauthorized
			case MediaTypeViolation:
				if status != http.StatusUnauthorized {
					status = http.StatusUnsupportedMediaType
				}
			}
		}
		result.Problem = requestProblem(status, op, result.Violations)
	}
	return result
}
