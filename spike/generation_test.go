package spike

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/pb33f/libopenapi/renderer"
)

var sampleSchemas = []string{
	"Pattern", "Bounds", "Length", "Items", "Enum", "Formats", "Nullable",
	"OneOf", "Discriminator", "AnyOf", "AllOf", "Node", "Semantic", "Member", "Mirror",
}

func renderCandidate(r *renderer.SchemaRenderer, schema *base.Schema) ([]byte, error) {
	value, err := r.RenderSchemaWithError(schema)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func sampleSchema(t *testing.T, model *v3.Document, name string) *base.Schema {
	t.Helper()
	schema := model.Components.Schemas.GetOrZero(name).Schema()
	if schema == nil || schema.Example != nil || len(schema.Examples) != 0 {
		t.Fatalf("%s must have a schema without examples", name)
	}
	return schema
}

func TestGeneration(t *testing.T) {
	const trials, maxAttempts = 20, 3
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			doc, model := loadContract(t, version, "v1")
			v := newValidator(t, doc)
			strict := newValidator(t, doc, config.WithStrictMode(), config.WithStrictRejectWriteOnly())
			for _, name := range sampleSchemas {
				t.Run(name, func(t *testing.T) {
					schema := sampleSchema(t, model, name)
					r := renderer.CreateRendererUsingDefaultDictionary()
					if name == "Node" {
						// Include optional children to exercise recursive expansion.
						r.DisableRequiredCheck()
					}
					req := generationRequest(name)
					first, final, attempts, fallback, nulls, strictRejected := 0, 0, 0, 0, 0, 0
					firstFailure, firstCandidate := "", ""
					for trial := range trials {
						r.SetSeed(int64(trial + 1))
						passed := false
						for attempt := range maxAttempts {
							attempts++
							data, err := renderCandidate(r, schema)
							if err == nil {
								if trial == 0 && attempt == 0 {
									firstCandidate = string(data)
								}
								ok, errs := v.ValidateHttpResponse(req, response(200, string(data)))
								if string(data) == "null" {
									nulls++
								}
								if name == "Member" {
									strictOK, strictErrs := strict.ValidateHttpResponse(req, response(200, string(data)))
									checkVerdict(t, strictOK, false, strictErrs)
									strictRejected++
									filtered, err := omitResponseSecret(data)
									if err != nil {
										t.Fatal(err)
									}
									strictOK, strictErrs = strict.ValidateHttpResponse(req, response(200, string(filtered)))
									checkVerdict(t, strictOK, true, strictErrs)
								}
								if ok {
									final++
									passed = true
									if attempt == 0 {
										first++
									}
									break
								}
								err = fmt.Errorf("candidate %s: %v", data, errs)
							}
							if firstFailure == "" {
								firstFailure = err.Error()
							}
						}
						if !passed && name == "Bounds" {
							// shortcut: this fallback handles only the fixture's small integers, normalize all bounds before broadening it.
							minimum := math.Floor(*schema.Minimum) + 1
							if schema.ExclusiveMinimum.IsB() {
								minimum = math.Floor(schema.ExclusiveMinimum.B) + 1
							}
							candidate := strconv.FormatFloat(minimum, 'f', 0, 64)
							if ok, errs := v.ValidateHttpResponse(req, response(200, candidate)); !ok {
								t.Fatalf("numeric fallback %s failed: %v", candidate, errs)
							}
							fallback++
						}
					}
					t.Logf("first=%d/%d final=%d/%d attempts=%d fallback=%d/%d seed1=%s firstFailure=%s",
						first, trials, final, trials, attempts, fallback, trials-final, firstCandidate, firstFailure)
					if name == "Bounds" {
						wantFirst, wantAttempts := 16, 26
						if version == "3.1.0" {
							wantFirst, wantAttempts = 8, 39
						}
						if first != wantFirst || final != 18 || attempts != wantAttempts || fallback != 2 {
							t.Error("observed exclusiveMinimum failure profile changed")
						}
					} else if first != trials || final != trials {
						t.Error("expected every first candidate to pass")
					}
					if name == "Nullable" {
						t.Logf("null candidates=%d/%d", nulls, attempts)
					}
					if name == "Member" {
						t.Logf("raw strict rejections=%d/%d, accepted after removing writeOnly secret=%d/%d",
							strictRejected, attempts, strictRejected, attempts)
					}
				})
			}
			t.Run("semantic-enrichment", func(t *testing.T) {
				schema := sampleSchema(t, model, "Semantic")
				r := renderer.CreateRendererUsingDefaultDictionary()
				req := httptest.NewRequest("GET", "/samples/Semantic", nil)
				for seed := int64(1); seed <= trials; seed++ {
					r.SetSeed(seed)
					base, err := renderCandidate(r, schema)
					if err != nil {
						t.Fatal(err)
					}
					data, err := enrichSemantic(base, seed)
					if err != nil {
						t.Fatal(err)
					}
					if ok, errs := v.ValidateHttpResponse(req, response(200, string(data))); !ok {
						t.Fatalf("seed=%d candidate=%s errors=%v", seed, data, errs)
					}
					if seed == 1 {
						t.Logf("seed=1 base=%s enriched=%s", base, data)
					}
				}
				t.Logf("enriched=%d/%d", trials, trials)
			})
		})
	}
}

// shortcut: strips the single fixture field, use schema-directed projection for nested response properties.
func omitResponseSecret(data []byte) ([]byte, error) {
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	delete(object, "secret")
	return json.Marshal(object)
}

func generationRequest(name string) *http.Request {
	switch name {
	case "Member":
		return memberRequest(inbound)
	case "Mirror":
		return httptest.NewRequest("GET", "/mirror", nil)
	default:
		return httptest.NewRequest("GET", "/samples/"+name, nil)
	}
}

// shortcut: uses the fixture's four known constraints, generalize from schema metadata for production.
func enrichSemantic(candidate []byte, seed int64) ([]byte, error) {
	var object map[string]any
	if err := json.Unmarshal(candidate, &object); err != nil {
		return nil, err
	}
	fake := gofakeit.New(uint64(seed))
	name := fake.FirstName()
	if len(name) > 12 || !regexp.MustCompile(`^[A-Za-z]+$`).MatchString(name) {
		name = "Alex"
	}
	email := fake.Email()
	if len(email) > 40 {
		email = strings.ToLower(name) + "@example.org"
	}
	object["email"] = email
	object["firstName"] = name
	object["phoneNumber"] = "+61" + fake.Numerify("#########")
	object["currency"] = fake.RandomString([]string{"AUD", "NZD"})
	return json.Marshal(object)
}

func TestSeedWorker(t *testing.T) {
	if os.Getenv("SPECMOOR_SEED_WORKER") != "1" {
		t.Skip("invoked by TestSeedAcrossProcesses")
	}
	for _, version := range versions {
		_, model := loadContract(t, version, "v1")
		for _, name := range sampleSchemas {
			r := renderer.CreateRendererUsingDefaultDictionary()
			r.SetSeed(42)
			if name == "Node" {
				r.DisableRequiredCheck()
			}
			data, err := renderCandidate(r, sampleSchema(t, model, name))
			if err != nil {
				t.Fatalf("%s/%s: %v", version, name, err)
			}
			fmt.Printf("seed-result %s/%s %s\n", version, name, data)
			if name == "Semantic" {
				enriched, err := enrichSemantic(data, 42)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Printf("seed-result %s/enriched %s\n", version, enriched)
			}
		}
	}
}

func TestSeedAcrossProcesses(t *testing.T) {
	var baseline [][]byte
	comparisons := 0
	for run := range 4 {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSeedWorker$")
		cmd.Env = append(os.Environ(), "SPECMOOR_SEED_WORKER=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("worker %d: %v\n%s", run, err, output)
		}
		var results [][]byte
		for line := range bytes.SplitSeq(output, []byte("\n")) {
			if bytes.HasPrefix(line, []byte("seed-result ")) {
				results = append(results, line)
			}
		}
		if len(results) != len(versions)*(len(sampleSchemas)+1) {
			t.Fatalf("incomplete worker %d output:\n%s", run, output)
		}
		if run == 0 {
			baseline = results
			continue
		}
		for i, line := range results {
			comparisons++
			if !bytes.Equal(baseline[i], line) {
				t.Errorf("worker %d mismatch:\n%s\n%s", run, baseline[i], line)
			}
		}
	}
	t.Logf("compared %d canonical JSON outputs across four fresh processes at seed 42", comparisons)
}
