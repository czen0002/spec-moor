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
	// A deferred Content-Length is checked for presence during Reconciliation.
	ValidateResponseMetadata(op *contract.Operation, status int, headers http.Header, deferContentLength bool) ([]Violation, error)
}

// Validator checks both directions against the Operations of one Contract.
type Validator interface {
	RequestValidator
	ResponseMetadataValidator
}
