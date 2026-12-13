package libopenapi

import (
	"iter"
	"slices"

	"github.com/czen/specmoor/internal/contract"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

func responseEntries(responses *v3.Responses) iter.Seq2[string, *v3.Response] {
	return func(yield func(string, *v3.Response) bool) {
		if responses == nil {
			return
		}
		for key, response := range responses.Codes.FromOldest() {
			if !yield(key, response) {
				return
			}
		}
		if responses.Default != nil {
			yield("default", responses.Default)
		}
	}
}

func responseDeclarations(responses *v3.Responses) []contract.ResponseDeclaration {
	var declarations []contract.ResponseDeclaration
	for key, response := range responseEntries(responses) {
		declarations = append(declarations, contract.ResponseDeclaration{
			Key: key, MediaTypes: slices.Collect(response.Content.KeysFromOldest()),
		})
	}
	return declarations
}
