package generator_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/validation"
)

func TestGeneratedCandidatesMustPassValidationWithinRetryBudget(t *testing.T) {
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{{
		ID: "getSample", Method: http.MethodGet, Path: "/sample",
		Responses: []contract.ResponseDeclaration{{Key: "200", MediaTypes: []string{"application/json"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.ResolveOperation("getSample")
	for _, budget := range []struct {
		name    string
		retries int
	}{{"zero", 0}, {"default", 3}, {"maximum", 10}} {
		t.Run(budget.name, func(t *testing.T) {
			for _, mode := range []config.ValidationMode{config.Strict, config.Warning, config.Disabled} {
				t.Run(string(mode), func(t *testing.T) {
					boundary := &generationBoundary{}
					g := generator.New(config.Generation{Seed: 42, MaxRetries: budget.retries}, boundary, boundary)
					got := g.Respond(&op, nil, mode, generator.Preference{})
					if got.Problem == nil || got.Problem.Status != 500 ||
						got.Problem.Type != "https://specmoor.dev/problems/response-generation-failed" ||
						len(got.Problem.Violations) != 1 || got.Problem.Violations[0].Reason != "The generated number must be larger." {
						t.Fatalf("generation result = %+v", got)
					}
					if want := 1 + budget.retries; len(boundary.seeds) != want || boundary.validated != want {
						t.Fatalf("rendered=%d validated=%d want=%d", len(boundary.seeds), boundary.validated, want)
					}
					if boundary.seeds[0] != -8627954824163884015 {
						t.Fatalf("first attempt seed = %d", boundary.seeds[0])
					}
				})
			}
		})
	}
}

type generationBoundary struct {
	seeds          []int64
	validated      int
	exampleLookups int
	examples       generator.Examples
	accept         bool
	invalidBody    string
	validationErr  error
}

func (b *generationBoundary) Render(_ generator.Target, seed int64) ([]byte, error) {
	b.seeds = append(b.seeds, seed)
	return []byte("0"), nil
}

func (b *generationBoundary) Examples(generator.Target) generator.Examples {
	b.exampleLookups++
	return b.examples
}

func (b *generationBoundary) ValidateResponse(_ *contract.Operation, _ int, _ http.Header, body []byte) ([]validation.Violation, error) {
	b.validated++
	if b.validationErr != nil {
		return nil, b.validationErr
	}
	if b.accept && string(body) != b.invalidBody {
		return nil, nil
	}
	return []validation.Violation{{Direction: validation.OutboundDirection, Reason: "The generated number must be larger."}}, nil
}

func (b *generationBoundary) ValidateResponseMetadata(*contract.Operation, int, http.Header) ([]validation.Violation, error) {
	return nil, b.validationErr
}

func TestExamplePrecedenceAndPreference(t *testing.T) {
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{{
		ID: "readExample", Method: http.MethodGet, Path: "/example",
		Responses: []contract.ResponseDeclaration{
			{Key: "200", MediaTypes: []string{"application/json"}},
			{Key: "2XX", MediaTypes: []string{"application/json"}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.ResolveOperation("readExample")
	for _, test := range []struct {
		name, requested, body, honored string
		singular                       []byte
		ignore                         bool
		source                         generator.Source
	}{
		{"named preference", "zeta", `"last"`, "zeta", []byte(`"singular"`), false, generator.ExampleResponse},
		{"singular", "missing", `"singular"`, "", []byte(`"singular"`), false, generator.ExampleResponse},
		{"lexical", "", `"first"`, "", nil, false, generator.ExampleResponse},
		{"invalid preference with singular", "zzInvalid", `"singular"`, "", []byte(`"singular"`), false, generator.ExampleResponse},
		{"invalid preference with lexical", "zzInvalid", `"first"`, "", nil, false, generator.ExampleResponse},
		{"ignore", "zeta", "0", "", []byte(`"singular"`), true, generator.GeneratedResponse},
	} {
		for _, mode := range []config.ValidationMode{config.Strict, config.Warning, config.Disabled} {
			t.Run(test.name+"/"+string(mode), func(t *testing.T) {
				boundary := &generationBoundary{accept: true, invalidBody: "false", examples: generator.Examples{
					Singular: test.singular,
					Named:    map[string][]byte{"zeta": []byte(`"last"`), "alpha": []byte(`"first"`), "aardvark": nil, "zzInvalid": []byte("false")},
				}}
				g := generator.New(config.Generation{Seed: 42, IgnoreExamples: test.ignore}, boundary, boundary)
				got := g.Respond(&op, nil, mode, generator.Preference{Code: 201, Example: test.requested})
				if got.Err != nil || got.Problem != nil || got.Status != 201 || got.Source != test.source || string(got.Body) != test.body ||
					got.AppliedPreference != (generator.Preference{Code: 201, Example: test.honored}) || len(got.Violations) != 0 {
					t.Fatalf("response = %+v, body = %s", got, got.Body)
				}
				if test.honored != "" && boundary.validated != 1 {
					t.Fatalf("preferred example was checked %d times", boundary.validated)
				}
				if test.ignore && boundary.exampleLookups != 0 {
					t.Fatalf("looked up ignored examples %d times", boundary.exampleLookups)
				}
			})
		}
	}
	t.Run("validator error", func(t *testing.T) {
		want := errors.New("response validation unavailable")
		boundary := &generationBoundary{
			validationErr: want,
			examples: generator.Examples{
				Singular: []byte(`"fallback"`),
				Named:    map[string][]byte{"named": []byte(`"preferred"`)},
			},
		}
		g := generator.New(config.Generation{Seed: 42}, boundary, boundary)
		got := g.Respond(&op, nil, config.Disabled, generator.Preference{Example: "named"})
		if !errors.Is(got.Err, want) || got.Status != 0 || got.AppliedPreference != (generator.Preference{}) {
			t.Fatalf("response = %+v, want validation error %v", got, want)
		}
	})
}
