package validation

import (
	"net/http"

	"github.com/czen/specmoor/internal/contract"
)

// ResponseValidator checks status, headers and body for an already selected
// Operation. It detects Contract Violations without applying an enforcement mode.
type ResponseValidator interface {
	ValidateResponse(op *contract.Operation, status int, headers http.Header, body []byte) ([]Violation, error)
}

// ResponseMetadataValidator can also validate responses whose bytes depend on a request.
type ResponseMetadataValidator interface {
	ResponseValidator
	// Content-Length is checked after rendering when the Operation permits a body.
	ValidateResponseMetadata(op *contract.Operation, status int, headers http.Header) ([]Violation, error)
}

// Validator checks both directions against the Operations of one Contract.
type Validator interface {
	RequestValidator
	ResponseMetadataValidator
}
