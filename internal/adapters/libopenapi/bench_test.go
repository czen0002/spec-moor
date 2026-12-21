package libopenapi_test

import (
	"path/filepath"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
)

func BenchmarkContract(b *testing.B) {
	path := filepath.Join("../../../testdata/contracts", "3.1.0", "v1", "contract.yaml")
	loader := libopenapi.Loader{}
	b.Run("cold-parse-index-3.1", func(b *testing.B) {
		for b.Loop() {
			_, _, release, err := loader.Compile(path)
			if err != nil {
				b.Fatal(err)
			}
			release()
		}
	})
	b.Run("warm-request-3.1", func(b *testing.B) {
		c, validator, release, err := loader.Compile(path)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(release)

		for b.Loop() {
			request := migratedMemberRequest(migratedMemberBody)
			match := c.MatchRequest(request.Method, request.URL.EscapedPath())
			if match.Operation == nil {
				b.Fatal("missing updateMember Operation")
			}
			if findings := validator.ValidateRequest(match, request); len(findings) != 0 {
				b.Fatalf("valid request produced Contract Violations: %+v", findings)
			}
		}
	})
}
