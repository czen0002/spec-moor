// Package generator selects and validates fallback responses for a Service.
package generator

import (
	"github.com/czen/specmoor/internal/contract"
)

// Target identifies the selected wire response and media representation.
type Target struct {
	Operation *contract.Operation
	Status    int
	MediaType string
}

// SchemaRenderer produces one seeded response candidate for a selected representation.
type SchemaRenderer interface {
	Render(Target, int64) ([]byte, error)
}

// Examples contains eligible, wire-encoded examples for a representation.
type Examples struct {
	Singular []byte
	Named    map[string][]byte
}

type ResponseExamples interface {
	Examples(Target) Examples
}

type responseContent interface {
	SchemaRenderer
	ResponseExamples
}
