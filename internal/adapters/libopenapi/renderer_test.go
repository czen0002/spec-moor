package libopenapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/generator"
)

func TestCompiledRendererProducesWireRepresentations(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/vnd.sample+json:
              schema: {type: string, enum: [sample]}
            text/plain:
              schema: {type: integer, enum: [7]}
              examples:
                zero: {value: 0}
                false: {value: false}
            application/json: {}
            application/xml:
              schema: {type: object}
              examples:
                xml: {value: '<sample/>'}
`)
	c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	op, _ := c.ResolveOperation("sample")
	for _, tc := range []struct{ media, payload string }{
		{"application/vnd.sample+json", `"sample"`}, {"text/plain", "7"}, {"application/json", "null"}, {"application/xml", ""},
	} {
		t.Run(tc.media, func(t *testing.T) {
			target := generator.Target{Operation: &op, Status: 200, MediaType: tc.media}
			body, err := adapter.Render(target, 42)
			if tc.media == "application/xml" {
				if !errors.Is(err, generator.ErrUnsupportedMedia) || string(adapter.Examples(target).Named["xml"]) != "<sample/>" {
					t.Fatalf("unsupported synthesis error = %v or usable example missing", err)
				}
			} else if err != nil || string(body) != tc.payload {
				t.Fatalf("body = %q, error = %v", body, err)
			}
			if tc.media == "text/plain" {
				examples := adapter.Examples(target)
				if string(examples.Named["zero"]) != "0" || string(examples.Named["false"]) != "false" {
					t.Fatalf("plain scalar examples = %q", examples.Named)
				}
			}
		})
	}
}

func TestCompiledRendererSynthesizesPlainScalarAlternatives(t *testing.T) {
	for _, tc := range []struct {
		name, schema, body, problem string
		maxRetries                  int
	}{
		{"oneOf object first", "{oneOf: [{type: object}, {type: string, const: OK}]}", "OK", "", 0},
		{"oneOf scalar first", "{oneOf: [{type: string, const: OK}, {type: object}]}", "OK", "", 0},
		{"anyOf array first", "{anyOf: [{type: array, items: {type: integer}}, {type: string, const: OK}]}", "OK", "", 0},
		{"anyOf scalar first", "{anyOf: [{type: string, const: OK}, {type: array, items: {type: integer}}]}", "OK", "", 0},
		{"nested alternatives", "{oneOf: [{type: object}, {anyOf: [{type: array}, {const: false}]}]}", "false", "", 0},
		{"enum-only scalar alternative", "{anyOf: [{type: object}, {enum: [false]}]}", "false", "", 0},
		{"alternative wraps allOf", "{anyOf: [{type: object}, {allOf: [{type: string, const: OK}]}]}", "OK", "", 0},
		{"allOf wraps alternative", "{allOf: [{anyOf: [{type: object}, {type: string, const: OK}]}]}", "OK", "", 0},
		{"nested conjunction retains its literal", "{anyOf: [{type: object}, {allOf: [{const: OK}, {type: string, minLength: 2}]}]}", "OK", "", 0},
		{"nested conjunction enforces other constraints", "{anyOf: [{type: object}, {allOf: [{const: OK}, {type: string, minLength: 3}]}]}", "", "response-generation-failed", 0},
		{"outer scalar constraints", "{type: string, enum: [OK], anyOf: [{type: object}, {type: number}, {type: string}]}", "OK", "", 0},
		{"plain string or positional array", `{type: [string, array], pattern: '^OK$', prefixItems: [{type: integer}]}`, "OK", "", 0},
		{"objects only", "{oneOf: [{type: object}, {type: object, required: [name]}]}", "", "unsupported-response-media-type", 0},
		{"arrays only", "{anyOf: [{type: array, items: {type: integer}}, {type: array, items: {type: string}}]}", "", "unsupported-response-media-type", 0},
		{"overlapping scalar branches", "{oneOf: [{type: object}, {const: OK}, {type: string}]}", "", "response-generation-failed", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      responses:
        '200':
          description: Sample
          content:
            text/plain:
              schema: `+tc.schema+"\n")
			c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			op, _ := c.ResolveOperation("GET /sample")
			g := generator.New(config.Generation{Seed: 42}, adapter, adapter)
			result := g.Respond(&op, nil, config.Disabled, generator.Preference{})
			if tc.problem != "" {
				if result.Problem == nil || result.Problem.Type != "https://specmoor.dev/problems/"+tc.problem {
					t.Fatalf("problem = %+v, want %s", result.Problem, tc.problem)
				}
			} else if result.Err != nil || result.Problem != nil || result.Status != http.StatusOK || string(result.Body) != tc.body {
				t.Fatalf("response = %+v, body = %q, want %q", result, result.Body, tc.body)
			}
			if tc.maxRetries > 0 {
				retrying := generator.New(config.Generation{Seed: 42, MaxRetries: tc.maxRetries}, adapter, adapter)
				result = retrying.Respond(&op, nil, config.Disabled, generator.Preference{})
				if result.Err != nil || result.Problem != nil || result.Status != http.StatusOK ||
					len(result.Body) == 0 || string(result.Body) == "OK" {
					t.Fatalf("response after retries = %+v, body = %q, want a string distinct from OK", result, result.Body)
				}
			}
		})
	}
}

func TestCompiledRendererSynthesizesPlainScalarEnums(t *testing.T) {
	for _, tc := range []struct{ name, schema, body string }{
		{"nullable boolean", `{type: [boolean, 'null'], enum: [false, null]}`, "false"},
		{"nullable boolean reversed", `{type: ['null', boolean], enum: [null, false]}`, "false"},
		{"mixed string", `{type: [object, string], enum: [OK, {name: object}]}`, "OK"},
		{"mixed string reversed", `{type: [string, object], enum: [{name: object}, OK]}`, "OK"},
		{"untyped", `{enum: [[], null, OK]}`, "OK"},
		{"wrapped enum", `{allOf: [{anyOf: [{type: object}, {enum: [false, {name: object}, OK]}]}, {type: string}]}`, "OK"},
		{"typed number", `{type: integer, enum: [1.5, 7.0, true]}`, "7.0"},
		{"const takes precedence", `{type: string, const: OK, enum: [GO, OK]}`, "OK"},
		{"objects only", `{enum: [{name: object}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            text/plain:
              schema: `+tc.schema+"\n")
			c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			op, _ := c.ResolveOperation("sample")
			for _, seed := range []int64{1, 2, 3, 42} {
				g := generator.New(config.Generation{Seed: seed}, adapter, adapter)
				result := g.Respond(&op, nil, config.Strict, generator.Preference{})
				if tc.body == "" {
					if result.Status != http.StatusNotImplemented || result.Problem == nil ||
						result.Problem.Type != "https://specmoor.dev/problems/unsupported-response-media-type" {
						t.Errorf("seed %d response = %+v, want unsupported response media", seed, result)
					}
				} else if result.Err != nil || result.Problem != nil || result.Status != http.StatusOK || string(result.Body) != tc.body {
					t.Errorf("seed %d response = %+v, body = %q, want %q", seed, result, result.Body, tc.body)
				}
			}
		})
	}
}

func TestCompiledRendererProjectsNestedResponseFields(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema:
                type: object
                required: [items, info]
                properties:
                  items:
                    type: array
                    minItems: 1
                    items:
                      type: object
                      required: [id, secret]
                      properties:
                        id: {type: integer, enum: [8], example: 99}
                        secret: {type: string, writeOnly: true}
                  info:
                    type: object
                    properties:
                      optional: {type: string}
`)
	c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	op, _ := c.ResolveOperation("sample")
	target := generator.Target{Operation: &op, Status: 200, MediaType: "application/json"}
	body, err := adapter.Render(target, 42)
	if err != nil || string(body) != `{"info":{},"items":[{"id":8}]}` {
		t.Fatalf("body = %s, error = %v", body, err)
	}
	findings, err := adapter.ValidateResponse(&op, 200, http.Header{"Content-Type": {"application/json"}}, body)
	if err != nil || len(findings) != 0 {
		t.Fatalf("Contract Violations = %+v, error = %v", findings, err)
	}
}

func TestCompiledRendererPreservesEnumOnlyScalarLiterals(t *testing.T) {
	generateFallbackResponse(t, "3.1.0",
		`{type: object, required: [amount, names], properties: {amount: {enum: [9007199254740993]}, names: {type: array, items: {enum: [OK]}}}}`,
		`{"amount":9007199254740993,"names":["OK"]}`)
}

func TestCompiledResponseValidatesExactNumericLiterals(t *testing.T) {
	for _, test := range []struct{ name, media, schema, exact, rounded string }{
		{"JSON enum", "application/json", `{type: number, enum: [0.10000000000000001, 0.20000000000000001]}`, "0.10000000000000001", "0.1"},
		{"plain enum", "text/plain", `{enum: [0.10000000000000001]}`, "0.10000000000000001", "0.1"},
		{"nested const", "application/json", `{properties: {values: {const: [0.10000000000000001]}}}`, `{"values":[0.10000000000000001]}`, `{"values":[0.1]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "contract.yaml", fmt.Sprintf(`openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      responses:
        '200':
          description: Sample
          content:
            %s:
              schema: %s
`, test.media, test.schema))
			c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			op, _ := c.ResolveOperation("GET /sample")
			headers := http.Header{"Content-Type": {test.media}}
			findings, err := adapter.ValidateResponse(&op, http.StatusOK, headers, []byte(test.exact))
			if err != nil || len(findings) != 0 {
				t.Errorf("exact value findings = %+v, error = %v", findings, err)
			}
			findings, err = adapter.ValidateResponse(&op, http.StatusOK, headers, []byte(test.rounded))
			if err != nil || len(findings) != 1 {
				t.Errorf("rounded value findings = %+v, error = %v", findings, err)
			}
		})
	}
}

func TestCompiledRendererSamplesExactNestedNumericChoices(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema:
                type: object
                required: [amount]
                properties:
                  amount: { type: number, enum: [0.10000000000000001, 0.10000000000000002] }
`)
	c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	op, _ := c.ResolveOperation("GET /sample")
	seen := make(map[string]bool)
	for seed := int64(1); seed <= 16; seed++ {
		g := generator.New(config.Generation{Seed: seed}, adapter, adapter)
		result := g.Respond(&op, nil, config.Disabled, generator.Preference{})
		if result.Err != nil || result.Problem != nil || result.Status != http.StatusOK {
			t.Fatalf("seed %d response = %+v", seed, result)
		}
		seen[string(result.Body)] = true
	}
	if !seen[`{"amount":0.10000000000000001}`] || !seen[`{"amount":0.10000000000000002}`] || len(seen) != 2 {
		t.Errorf("responses = %v, want both exact authored values", seen)
	}
}

func TestCompiledRendererSynthesizesNestedComposedScalars(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: object, required: [label, flags, overlap], properties: {
                label: {type: string, anyOf: [{type: object}, {const: OK}]},
                flags: {type: array, items: {type: boolean, oneOf: [{type: object}, {const: false}]}},
                overlap: {type: string, pattern: '^GO$', oneOf: [{const: OK}, {type: string}]}}}`,
		`{"flags":[false],"label":"OK","overlap":"GO"}`)
}

func TestCompiledRendererRepairsExactNumericRegions(t *testing.T) {
	cases := []struct {
		name, schema, want string
	}{
		{"integer singleton", "{type: integer, minimum: 9007199254740993, maximum: 9007199254740993}", "9007199254740993"},
		{"decimal singleton", "{type: number, minimum: 0.123456789012345678, maximum: 0.123456789012345678}", "0.123456789012345678"},
		{"inclusive", "{type: number, minimum: 0.25, maximum: 0.3, multipleOf: 0.1}", "0.3"},
		{"exclusive", "{type: number, exclusiveMinimum: 0.01, exclusiveMaximum: 0.02}", "0.015"},
		{"lower only", "{type: integer, exclusiveMinimum: 150, multipleOf: 8}", "152"},
		{"upper only", "{type: integer, exclusiveMaximum: -11, multipleOf: 4}", "-12"},
		{"integer multiple of decimal", "{type: integer, minimum: 11, maximum: 12, multipleOf: 0.3}", "12"},
		{"overlap", "{allOf: [{type: number, minimum: 0.11, multipleOf: 0.06}, {maximum: 0.15, multipleOf: 0.04}]}", "0.12"},
		{"missing integer", "{type: integer, exclusiveMinimum: 1, exclusiveMaximum: 2}", ""},
		{"missing multiple", "{type: number, exclusiveMinimum: 0.1, exclusiveMaximum: 0.2, multipleOf: 0.1}", ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			generateFallbackResponse(t, "3.1.0", test.schema, test.want)
		})
	}
	t.Run("OpenAPI 3.0 exclusive bounds", func(t *testing.T) {
		generateFallbackResponse(t, "3.0.3", "{type: integer, minimum: 1, exclusiveMinimum: true, maximum: 3, exclusiveMaximum: true}", "2")
	})
}

func generateFallbackResponse(t *testing.T, version, schema, want string) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "contract.yaml", "openapi: "+version+`
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema: `+schema+"\n")
	c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	op, _ := c.ResolveOperation("sample")
	g := generator.New(config.Generation{Seed: 42}, adapter, adapter)
	result := g.Respond(&op, nil, config.Disabled, generator.Preference{})
	if want == "" {
		if result.Problem == nil || result.Problem.Type != "https://specmoor.dev/problems/response-generation-failed" || len(result.Body) != 0 {
			t.Fatalf("empty region response = %+v", result)
		}
		return
	}
	if result.Err != nil || result.Problem != nil || string(result.Body) != want {
		t.Fatalf("response = %+v, body = %s, want %s", result, result.Body, want)
	}
}

func TestCompiledRendererCombinesRequiredPropertiesAcrossAllOf(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{allOf: [{required: [count]},
                {type: object, properties: {count: {type: integer, enum: [7]}, optional: {type: boolean}}}]}`, `{"count":7}`)
}

func TestCompiledRendererEnrichesOnlyEligibleSemanticProperties(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema:
                type: object
                required: [email, firstName, lastName, phoneNumber, uuid, postcode, Email]
                properties:
                  email: {type: string, format: email}
                  firstName: {type: string, pattern: '^X{5}$'}
                  lastName: {type: string, format: date-time}
                  phoneNumber: {type: string, enum: ['555-555-5555']}
                  uuid: {type: string, format: uuid}
                  postcode: {type: string, maxLength: 2}
                  Email: {type: string, format: email}
`)
	c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	op, _ := c.ResolveOperation("GET /sample")
	g := generator.New(config.Generation{Seed: 42}, adapter, adapter)
	result := g.Respond(&op, nil, config.Strict, generator.Preference{})
	if result.Err != nil || result.Problem != nil || result.Status != 200 {
		t.Fatalf("result = %+v", result)
	}
	var object map[string]string
	if err := json.Unmarshal(result.Body, &object); err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(object["email"], ".com") && len(strings.Split(object["email"], "@")[0]) == 3 {
		t.Fatalf("email retains its un-enriched three-letter local part: %s", result.Body)
	}
	if !strings.HasSuffix(object["Email"], ".com") || len(strings.Split(object["Email"], "@")[0]) != 3 ||
		object["firstName"] != "XXXXX" || object["lastName"] != "2025-01-01T12:00:00Z" ||
		object["phoneNumber"] != "555-555-5555" || len(object["postcode"]) != 2 {
		t.Fatalf("constrained or case-sensitive properties = %s", result.Body)
	}
}

func TestCompiledRendererAppliesDependentSchemaWithScalarTrigger(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: object, required: [id], properties: {id: {type: integer, enum: [7]}},
                dependentSchemas: {id: {type: object, required: [title], properties: {title: {type: string, enum: [ok]}}}}}`, `{"id":7,"title":"ok"}`)
}

func TestCompiledRendererSkipsDependentSchemaWithoutTrigger(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: object, properties: {id: {type: integer, enum: [7]}},
                dependentSchemas: {id: {required: [title], properties: {title: {const: ok}}}}}`, `{}`)
}

func TestCompiledRendererSkipsDependentSchemaWithWriteOnlyTrigger(t *testing.T) {
	const hideSecret = `id: {properties: {secret: {writeOnly: true}}}`
	const requireExtra = `secret: {required: [extra], properties: {extra: {const: extra}}}`
	for _, test := range []struct{ name, dependencies string }{
		{"writeOnly first", hideSecret + ", " + requireExtra},
		{"required first", requireExtra + ", " + hideSecret},
	} {
		t.Run(test.name, func(t *testing.T) {
			generateFallbackResponse(t, "3.1.0", `{type: object, required: [id, secret],
                properties: {id: {const: 7}, secret: {const: private}},
                dependentSchemas: {`+test.dependencies+`}}`, `{"id":7}`)
		})
	}
}

func TestCompiledRendererFollowsDependentSchemasTriggeredByGeneratedProperties(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: object, required: [id], properties: {id: {const: null}, title: {type: string}},
                dependentSchemas: {id: {required: [title], properties: {title: {const: ok}}}, title: {required: [count], properties: {count: {const: 4}}}}}`, `{"count":4,"id":null,"title":"ok"}`)
}

func TestCompiledRendererAppliesDependentConstraintsToRenderedProperties(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: object, required: [id, title], properties: {id: {const: 7}, title: {type: string}},
                dependentSchemas: {id: {required: [title], properties: {title: {const: zz}}}}}`, `{"id":7,"title":"zz"}`)
}

func TestCompiledRendererSynthesizesDependentStringNarrowing(t *testing.T) {
	t.Run("pattern", func(t *testing.T) {
		generateFallbackResponse(t, "3.1.0", `{type: object, required: [id, title], properties: {id: {const: 7}, title: {type: string}},
                dependentSchemas: {id: {properties: {title: {pattern: '^long-narrowed-title$'}}}}}`, `{"id":7,"title":"long-narrowed-title"}`)
	})
	t.Run("length", func(t *testing.T) {
		generateFallbackResponse(t, "3.1.0", `{type: object, required: [id, title], properties: {id: {const: 7}, title: {type: string}},
                dependentSchemas: {id: {properties: {title: {maxLength: 0}}}}}`, `{"id":7,"title":""}`)
	})
}

func TestCompiledRendererSynthesizesPrefixItems(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: array, minItems: 2,
                prefixItems: [{type: integer, minimum: 4, maximum: 4}, {type: string, const: ok}, {type: boolean}]}`, `[4,"ok"]`)
}

func TestCompiledRendererSynthesizesItemsAfterPrefix(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{allOf: [{type: array, minItems: 3},
                {prefixItems: [{const: 4}, {const: ok}], items: {const: false}}]}`, `[4,"ok",false]`)
}

func TestCompiledRendererBoundsPositionalArrayWithNestedItems(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: array, minItems: 2, maxItems: 2,
                prefixItems: [{const: 0}], items: {type: array, minItems: 3, items: {const: 4}}}`, `[0,[4,4,4]]`)
}

func TestCompiledRendererSynthesizesItemsFromAnotherAllOfMember(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: array, minItems: 2, maxItems: 2,
                prefixItems: [{const: [4,4,4]}],
                allOf: [{type: array, minItems: 2, items: {type: array, minItems: 3, items: {const: 4}}}]}`, `[[4,4,4],[4,4,4]]`)
}

func TestCompiledRendererReplacesItemsThatFailPrefixConstraints(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{type: array, minItems: 3, contains: {const: 4},
                prefixItems: [{const: ok}, {const: false}], items: {const: 4}}`, `["ok",false,4]`)
}

func TestCompiledRendererKeepsContainsMinimumWithPrefixItems(t *testing.T) {
	for _, test := range []struct{ name, minimum, want string }{
		{"default", "", `[4]`},
		{"optional", "minContains: 0,", `[]`},
		{"empty array", "minContains: 0, maxItems: 0,", `[]`},
		{"multiple", "minContains: 2,", `[4,4]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			generateFallbackResponse(t, "3.1.0", `{type: array, contains: {const: 4}, `+test.minimum+`
                prefixItems: [{const: 4}], items: {const: 4}}`, test.want)
		})
	}
}

func TestCompiledRendererPreservesItemsThatMatchPrefixAndContains(t *testing.T) {
	for _, test := range []struct{ name, prefix, items string }{
		{"unconstrained prefix", "{}", "{type: integer, enum: [4]}"},
		{"enum prefix", "{type: integer, enum: [3, 4]}", "{const: 4}"},
		{"bounded prefix", "{type: integer, minimum: 3, maximum: 4}", "{const: 4}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			generateFallbackResponse(t, "3.1.0", `{type: array, minItems: 1, prefixItems: [`+test.prefix+`],
                items: `+test.items+`, contains: {const: 4}}`, `[4]`)
		})
	}
}

func TestCompiledRendererPreservesValidArrayFromUntaggedAlternative(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{oneOf: [{type: array, minItems: 1, prefixItems: [{const: 4}], items: {const: 4}}]}`, `[4]`)
}

func TestCompiledRendererPreservesArrayRequiredOutsideUntaggedAlternative(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{contains: {const: 4}, oneOf: [
                {type: array, prefixItems: [{}], items: {const: 4}}]}`, `[4]`)
}

func TestCompiledRendererPreservesValidArrayWithUnresolvedDiscriminator(t *testing.T) {
	generateFallbackResponse(t, "3.1.0", `{discriminator: {propertyName: kind}, oneOf: [
                {type: object, required: [kind, values], properties: {kind: {const: x}, values:
                {type: array, minItems: 1, prefixItems: [{const: 4}], items: {const: 4}}}}]}`, `{"kind":"x","values":[4]}`)
}

func TestCompiledRendererRepairsOnlyDiscriminatedAlternatives(t *testing.T) {
	for _, test := range []struct {
		name, composition, discriminator, tag string
		wantRepair                            bool
		referenceFile                         string
	}{
		{"explicit reference oneOf", "oneOf", "discriminator: {propertyName: kind, mapping: {cat: '#/components/schemas/Cat'}}", "cat", true, ""},
		{"explicit component name oneOf", "oneOf", "discriminator: {propertyName: kind, mapping: {cat: Cat}}", "cat", true, ""},
		{"explicit component name self reference", "oneOf", "discriminator: {propertyName: kind, mapping: {cat: Cat}}", "cat", true, "./contract.yaml"},
		{"explicit component name external reference", "oneOf", "discriminator: {propertyName: kind, mapping: {cat: Cat}}", "cat", false, "other/contract.yaml"},
		{"explicit component name anyOf", "anyOf", "discriminator: {propertyName: kind, mapping: {cat: Cat}}", "cat", true, ""},
		{"implicit anyOf", "anyOf", "discriminator: {propertyName: kind}", "Cat", true, ""},
		{"unmatched explicit mapping", "oneOf", "discriminator: {propertyName: kind, mapping: {Cat: Dog}}", "Cat", false, ""},
		{"empty explicit mapping", "oneOf", "discriminator: {propertyName: kind, mapping: {Cat: ''}}", "Cat", false, ""},
		{"untagged oneOf", "oneOf", "", "cat", false, ""},
		{"untagged anyOf", "anyOf", "", "cat", false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			components := fmt.Sprintf(`components:
  schemas:
    Cat:
      type: object
      required: [kind, count, secret]
      properties:
        kind: {type: string, enum: [%s]}
        count: {type: integer, minimum: 111, maximum: 112, exclusiveMinimum: 111}
        secret: {type: string, writeOnly: true}
`, test.tag)
			if test.referenceFile == "other/contract.yaml" {
				writeFile(t, dir, test.referenceFile, components)
			}
			writeFile(t, dir, "contract.yaml", fmt.Sprintf(`openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema:
                %s:
                  - $ref: '%s#/components/schemas/Cat'
                  - type: string
                %s
`, test.composition, test.referenceFile, test.discriminator)+components)
			c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			op, _ := c.ResolveOperation("sample")
			g := generator.New(config.Generation{Seed: 42}, adapter, adapter)
			result := g.Respond(&op, nil, config.Strict, generator.Preference{})
			if !test.wantRepair {
				if result.Problem == nil || result.Problem.Type != "https://specmoor.dev/problems/response-generation-failed" {
					t.Fatalf("unselected alternative = %+v, body %s", result, result.Body)
				}
			} else if result.Problem != nil || result.Err != nil || string(result.Body) != fmt.Sprintf(`{"count":112,"kind":%q}`, test.tag) {
				t.Fatalf("discriminated alternative = %+v, body %s", result, result.Body)
			}
		})
	}
}

func TestCompiledRendererUsesRequiredFieldsFromEachSharedSchemaContext(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "contract.yaml", `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema:
                type: object
                required: [left, right]
                properties:
                  left:
                    allOf:
                      - required: [a]
                      - $ref: '#/components/schemas/Shared'
                  right:
                    allOf:
                      - required: [b]
                      - $ref: '#/components/schemas/Shared'
components:
  schemas:
    Shared:
      type: object
      properties:
        a: {type: integer, enum: [3]}
        b: {type: integer, enum: [4]}
`)
	c, adapter, release, err := (libopenapi.Loader{}).Compile(filepath.Join(dir, "contract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	op, _ := c.ResolveOperation("GET /sample")
	g := generator.New(config.Generation{Seed: 42}, adapter, adapter)
	result := g.Respond(&op, nil, config.Strict, generator.Preference{})
	if result.Err != nil || result.Problem != nil || string(result.Body) != `{"left":{"a":3},"right":{"b":4}}` {
		t.Fatalf("distinct shared schema contexts = %+v, body %s", result, result.Body)
	}
}
