package generator_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/validation"
)

func TestGenerationSourcesRetries(t *testing.T) {
	op := generationOperation(t)
	for _, passOn := range []int{4, 5} {
		var firstSeeds []int64
		for range 2 {
			boundary := &retryBoundary{passOn: passOn}
			g := generator.New(config.DefaultService().Generation, boundary, boundary)
			got, warnings, err := g.Generate(&op, 0, "schema")
			if passOn == 4 {
				if err != nil || got.Status != 200 || string(got.Body) != "0" {
					t.Fatalf("pass on attempt four: response=%+v err=%v", got, err)
				}
			} else if err == nil || got.Body != nil {
				t.Fatalf("exhaust attempts: response=%+v err=%v", got, err)
			}
			if len(warnings) != 0 || len(boundary.seeds) != 4 || boundary.validated != 4 ||
				boundary.seeds[0] == boundary.seeds[1] {
				t.Fatalf("warnings=%v seeds=%v validations=%d", warnings, boundary.seeds, boundary.validated)
			}
			if firstSeeds != nil && !slices.Equal(firstSeeds, boundary.seeds) {
				t.Fatalf("nondeterministic retries: first=%v next=%v", firstSeeds, boundary.seeds)
			}
			firstSeeds = boundary.seeds
		}
	}
}

func TestGenerationSourcesValidatorErrors(t *testing.T) {
	op := generationOperation(t)
	want := errors.New("validator unavailable")
	for _, source := range []string{"auto", "example", "schema"} {
		t.Run(source, func(t *testing.T) {
			boundary := &generationBoundary{
				examples:      generator.Examples{Singular: []byte("123")},
				validationErr: want,
			}
			g := generator.New(config.Generation{Seed: 42, MaxRetries: 3}, boundary, boundary)
			got, warnings, err := g.Generate(&op, 0, source)
			if !errors.Is(err, want) || got.Body != nil || len(warnings) != 0 || boundary.validated != 1 {
				t.Fatalf("response=%+v warnings=%v err=%v validations=%d", got, warnings, err, boundary.validated)
			}
			if source != "schema" && len(boundary.seeds) != 0 || source == "schema" && len(boundary.seeds) != 1 {
				t.Fatalf("attempts=%v", boundary.seeds)
			}
		})
	}
}

func TestGenerationSourcesMetadataValidationError(t *testing.T) {
	op := generationOperation(t)
	want := errors.New("response metadata validation unavailable")
	boundary := &metadataErrorBoundary{err: want}
	g := generator.New(config.Generation{Seed: 42}, boundary, boundary)
	got, warnings, err := g.Generate(&op, 0, "schema")
	if !errors.Is(err, want) || got.Body != nil || len(warnings) != 0 || boundary.validated != 0 {
		t.Fatalf("response=%+v warnings=%v err=%v validation calls=%d", got, warnings, err, boundary.validated)
	}
}

type metadataErrorBoundary struct {
	generationBoundary
	err error
}

func (b *metadataErrorBoundary) Render(generator.Target, int64) ([]byte, error) {
	return nil, generator.ErrUnsupportedMedia
}

func (b *metadataErrorBoundary) ValidateResponseMetadata(*contract.Operation, int, http.Header) ([]validation.Violation, error) {
	return nil, b.err
}

type retryBoundary struct {
	generationBoundary
	passOn int
}

func (b *retryBoundary) ValidateResponse(_ *contract.Operation, _ int, _ http.Header, _ []byte) ([]validation.Violation, error) {
	b.validated++
	if b.validated == b.passOn {
		return nil, nil
	}
	return []validation.Violation{{Kind: validation.BodyViolation, Direction: validation.OutboundDirection, Reason: "The generated number must be larger."}}, nil
}

func generationOperation(t *testing.T) contract.Operation {
	t.Helper()
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{{
		ID: "getSample", Method: http.MethodGet, Path: "/sample",
		Responses: []contract.ResponseDeclaration{{Key: "200", MediaTypes: []string{"application/json"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.ResolveOperation("getSample")
	return op
}
