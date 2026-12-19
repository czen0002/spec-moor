package validation

import (
	"net/http"

	"github.com/czen/specmoor/internal/contract"
)

// ViolationKind identifies which part of the exchange violated the Contract.
type ViolationKind string

const (
	BodyViolation       ViolationKind = "body"
	ParameterViolation  ViolationKind = "parameter"
	CredentialViolation ViolationKind = "credential"
	MediaTypeViolation  ViolationKind = "media-type"
	AcceptViolation     ViolationKind = "accept"
	StatusViolation     ViolationKind = "status"

	InboundDirection  = "inbound"
	OutboundDirection = "outbound"

	ProblemMediaType = "application/problem+json"
)

// Violation contains only Contract-derived locations and safe reasons. A
// present empty Pointer identifies the whole body.
type Violation struct {
	Kind              ViolationKind `json:"kind"`
	Direction         string        `json:"direction"`
	Reason            string        `json:"reason"`
	Pointer           *string       `json:"pointer,omitempty"`
	ParameterName     string        `json:"parameterName,omitempty"`
	ParameterLocation string        `json:"parameterLocation,omitempty"`
	SpecFile          string        `json:"specFile,omitempty"`
	SpecLine          int           `json:"specLine,omitempty"`
	SpecColumn        int           `json:"specColumn,omitempty"`
}

// Problem is a safe RFC 9457 response to a rejection.
type Problem struct {
	Type            string      `json:"type"`
	Title           string      `json:"title"`
	Status          int         `json:"status"`
	Detail          string      `json:"detail"`
	OperationAnchor string      `json:"operationAnchor,omitempty"`
	Violations      []Violation `json:"violations,omitempty"`
}

func requestProblem(status int, op *contract.Operation, violations []Violation) *Problem {
	var slug, detail string
	switch status {
	case http.StatusBadRequest:
		slug, detail = "request-contract-violation", "The request does not satisfy the Operation's Contract."
	case http.StatusUnauthorized:
		slug, detail = "authentication-required", "The Operation requires credentials."
	case http.StatusNotFound:
		slug, detail = "operation-not-found", "The Contract defines no Operation for this path."
	case http.StatusMethodNotAllowed:
		slug, detail = "method-not-allowed", "The Contract does not allow this method for the matched path."
	case http.StatusNotAcceptable:
		slug, detail = "not-acceptable", unacceptableResponseMedia
	case http.StatusUnsupportedMediaType:
		slug, detail = "unsupported-media-type", "The request media type is unsupported by the Operation."
	}
	return newProblem(status, slug, detail, op, violations)
}

// TemplateRenderProblem reports a request-time template error without source or data.
func TemplateRenderProblem(op *contract.Operation) *Problem {
	return newProblem(http.StatusInternalServerError, "template-render-failed",
		"The Rule response template could not be rendered.", op, nil)
}

func newProblem(status int, slug, detail string, op *contract.Operation, violations []Violation) *Problem {
	problem := &Problem{
		Type: "https://specmoor.dev/problems/" + slug, Title: http.StatusText(status),
		Status: status, Detail: detail, Violations: violations,
	}
	if op != nil {
		problem.OperationAnchor = op.Anchor()
	}
	return problem
}

// GenerationFailureProblem reports that no generated response satisfied the Contract.
func GenerationFailureProblem(op *contract.Operation, violations []Violation) *Problem {
	return newProblem(http.StatusInternalServerError, "response-generation-failed",
		"A response satisfying the Operation's Contract could not be generated.", op, violations)
}

// UnsupportedResponseMediaProblem reports a representation unavailable for synthesis.
func UnsupportedResponseMediaProblem(op *contract.Operation) *Problem {
	return newProblem(http.StatusNotImplemented, "unsupported-response-media-type",
		"The selected response media type is unsupported for synthesis.", op, nil)
}

// PayloadTooLargeProblem reports a request body over the runtime limit.
func PayloadTooLargeProblem(op *contract.Operation) *Problem {
	return newProblem(http.StatusRequestEntityTooLarge, "payload-too-large",
		"The request body exceeds 10 MiB.", op, nil)
}

// RequestBodyReadProblem reports an unreadable request payload without I/O details.
func RequestBodyReadProblem(op *contract.Operation) *Problem {
	return newProblem(http.StatusBadRequest, "request-contract-violation",
		"The request body could not be read.", op, nil)
}

// ServiceUnavailableProblem reports that no active Snapshot could be leased.
func ServiceUnavailableProblem() *Problem {
	return newProblem(http.StatusServiceUnavailable, "service-unavailable",
		"The Service has no active Snapshot.", nil, nil)
}
