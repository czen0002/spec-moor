package libopenapi_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/generator"
)

func TestFallbackGenerationRegressionAcrossTwentySeeds(t *testing.T) {
	const trials = 20
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join("../../../testdata/contracts", version, "v1", "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			for _, schema := range []string{"Pattern", "Bounds", "Length", "Items", "Enum", "Formats", "Nullable",
				"OneOf", "Discriminator", "AnyOf", "AllOf", "Node", "Semantic", "Member", "Mirror"} {
				t.Run(schema, func(t *testing.T) {
					anchor := "sample" + schema
					switch schema {
					case "Member":
						anchor = "updateMember"
					case "Mirror":
						anchor = "readMirror"
					}
					op, ok := c.ResolveOperation(anchor)
					if !ok {
						t.Fatalf("missing Operation %s", anchor)
					}
					respond := func(seed int64, retries int) (generator.Result, bool) {
						settings := config.Generation{Seed: seed, IgnoreExamples: true, MaxRetries: retries}
						g := generator.New(settings, adapter, adapter)
						result := g.Respond(&op, nil, config.Strict, generator.Preference{})
						ok := result.Problem == nil && result.Err == nil &&
							result.Status == http.StatusOK && result.Source == generator.GeneratedResponse
						if ok {
							switch schema {
							case "Bounds":
								var value int
								if err := json.Unmarshal(result.Body, &value); err != nil || value <= 2 || value > 6 {
									t.Errorf("seed %d generated %s, want an integer in (2, 6]", seed, result.Body)
								}
							case "Member":
								var member map[string]json.RawMessage
								if err := json.Unmarshal(result.Body, &member); err != nil || member["secret"] != nil {
									t.Errorf("seed %d generated %s, want a Member without secret", seed, result.Body)
								}
							}
						}
						return result, ok
					}
					first, final := 0, 0
					for seed := int64(1); seed <= trials; seed++ {
						if _, ok := respond(seed, 0); ok {
							first++
							final++
							continue
						}
						if result, ok := respond(seed, 3); ok {
							final++
						} else {
							t.Logf("base seed %d exhausted its budget: %v, %v", seed, result.Problem, result.Err)
						}
					}
					t.Logf("first=%d/%d final=%d/%d", first, trials, final, trials)
					if final != trials {
						t.Errorf("expected all %d positive trials to produce a valid fallback", trials)
					}
				})
			}
		})
	}
}
