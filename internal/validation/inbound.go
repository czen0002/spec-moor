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

// InboundResult carries the Operation match, safe findings and any rejection.
type InboundResult struct {
	Match      contract.RequestMatch
	Mode       config.ValidationMode
	Violations []Violation
	Problem    *Problem
}

func Inbound(c *contract.Contract, validator RequestValidator, request *http.Request, operationModes map[string]config.ValidationMode, cliMode config.ValidationMode, service config.Validation) InboundResult {
	match := c.MatchRequest(request.Method, request.URL.EscapedPath())
	result := InboundResult{Match: match}
	op := match.Operation
	if op == nil {
		status := http.StatusNotFound
		if len(match.Allow) > 0 {
			status = http.StatusMethodNotAllowed
		}
		result.Problem = requestProblem(status, nil, nil)
		return result
	}

	result.Mode = effectiveMode(operationModes[op.Anchor()], cliMode, service.Mode)
	if result.Mode == config.Disabled {
		return result
	}
	if service.Security == "presence" && !hasCredentials(request, op.Security()) {
		result.Violations = append(result.Violations, Violation{
			Kind: CredentialViolation, Direction: InboundDirection, Reason: "Required credentials are missing.",
		})
	}
	result.Violations = append(result.Violations, validator.ValidateRequest(match, request)...)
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

func effectiveMode(operation, cli, service config.ValidationMode) config.ValidationMode {
	if operation != "" {
		return operation
	}
	if cli != "" {
		return cli
	}
	return service
}
