package application_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/generator"
)

const fallbackContract = `openapi: 3.1.0
info: {title: Fallback, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema: {type: string, enum: [generated, example, rule]}
              examples:
                sample: {value: example}
                invalid: {value: false}
            application/xml:
              schema: {type: object}
        '204': {description: Empty}
`

func TestRuleActivationFallsBackToContractExample(t *testing.T) {
	root := writeRuleService(t, "version: 1\ncontract: ../contract.yaml\n", fallbackContract, `version: 1
rules:
  - {id: draft, enabled: false, operationId: sample, priority: 100, response: {status: 200, body: rule}}
`)
	service := loadPreparedRuleService(t, root)
	report, err := service.Reconcile(nil, config.Disabled)
	if err != nil || !report.Passed() || len(report.Violations) != 1 || report.Violations[0].Code != "ambiguous-fixed-representation" || report.Violations[0].Severity != "advisory" {
		t.Fatalf("disabled fixed representation: %+v, %v", report, err)
	}
	request := httptest.NewRequest(http.MethodGet, "/sample", nil)
	request.Header.Set("Accept", "application/json")
	got := service.EvaluateResponse(request, nil, "", generator.Preference{Example: "sample"})
	if got.Err != nil || got.Status != 200 || got.RuleID != "" || got.FallbackSource != generator.ExampleResponse || string(got.Body) != `"example"` {
		t.Fatalf("fallback = %+v", got)
	}
}

func TestServiceRespondsToUnmatchedRuleAndReportsAppliedPreference(t *testing.T) {
	dir := t.TempDir()
	writeGenerationFile(t, dir, "contract.yaml", fallbackContract)
	writeGenerationFile(t, dir, "service.yaml", "version: 1\ncontract: contract.yaml\ngeneration: {seed: 42}\n")
	if err := os.Mkdir(filepath.Join(dir, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeGenerationFile(t, filepath.Join(dir, "rules"), "sample.yaml", `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    match: {query: {configured: {exists: true}}}
    response: {status: 200, headers: {Content-Type: application/json}, body: rule}
`)
	service, err := application.LoadService(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	code := generator.Preference{Code: 200, Example: "sample"}
	result := service.EvaluateResponse(httptest.NewRequest(http.MethodGet, "/sample", nil), nil, "", code)
	if result.Err != nil || result.Status != 200 || string(result.Body) != `"example"` ||
		result.AppliedPreference != code || result.FallbackSource != generator.ExampleResponse {
		t.Fatalf("example result = %+v", result)
	}
	rule := service.EvaluateResponse(httptest.NewRequest(http.MethodGet, "/sample?configured", nil), nil, "", code)
	if rule.Err != nil || rule.Status != 200 || string(rule.Body) != `"rule"` || rule.RuleID != "configured" ||
		rule.AppliedPreference != (generator.Preference{}) {
		t.Fatalf("Rule result = %+v", rule)
	}
	noBody := service.EvaluateResponse(httptest.NewRequest(http.MethodGet, "/sample", nil), nil, "", generator.Preference{Code: 204, Example: "sample"})
	if noBody.Err != nil || noBody.Status != 204 || noBody.Headers.Get("Content-Type") != "" || len(noBody.Body) != 0 ||
		noBody.AppliedPreference != (generator.Preference{Code: 204}) {
		t.Fatalf("bodyless result = %+v", noBody)
	}
	for _, mode := range []config.ValidationMode{config.Strict, config.Warning, config.Disabled} {
		t.Run(string(mode), func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/sample", nil)
			invalid := service.EvaluateResponse(request, nil, mode, generator.Preference{Example: "invalid"})
			switch mode {
			case config.Strict:
				if invalid.Problem == nil || invalid.Problem.Type != "https://specmoor.dev/problems/response-contract-violation" ||
					invalid.AppliedPreference != (generator.Preference{}) {
					t.Fatalf("strict invalid example = %+v", invalid)
				}
			case config.Warning, config.Disabled:
				if invalid.Status != 200 || string(invalid.Body) != "false" || invalid.AppliedPreference != (generator.Preference{}) ||
					(len(invalid.Violations) > 0) != (mode == config.Warning) {
					t.Fatalf("invalid example = %+v", invalid)
				}
			}
		})
	}
	request := httptest.NewRequest(http.MethodGet, "/sample", nil)
	request.Header.Set("Accept", "application/xml")
	unsupported := service.EvaluateResponse(request, nil, "", generator.Preference{})
	if unsupported.Problem == nil || unsupported.Status != 501 ||
		unsupported.Problem.Type != "https://specmoor.dev/problems/unsupported-response-media-type" {
		t.Fatalf("XML synthesis response = %+v", unsupported)
	}
}

func TestServiceSynthesizesBooleanEnumFallback(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			writeGenerationFile(t, dir, "contract.yaml", "openapi: "+version+`
info: {title: Fallback, version: '1'}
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
                required: [enabled, flags]
                properties:
                  enabled: {type: boolean, enum: [false]}
                  flags: {type: array, items: {type: boolean, enum: [false]}}
            text/plain:
              schema: {type: boolean, enum: [false]}
`)
			writeGenerationFile(t, dir, "service.yaml", "version: 1\ncontract: contract.yaml\ngeneration: {seed: 42, maxRetries: 0}\n")
			service := loadGenerationService(t, dir)
			defer service.Close()
			for media, body := range map[string]string{
				"application/json": `{"enabled":false,"flags":[false]}`,
				"text/plain":       "false",
			} {
				t.Run(media, func(t *testing.T) {
					request := httptest.NewRequest(http.MethodGet, "/sample", nil)
					request.Header.Set("Accept", media)
					result := service.EvaluateResponse(request, nil, "", generator.Preference{})
					if result.Err != nil || result.Problem != nil || result.Status != http.StatusOK ||
						result.FallbackSource != generator.GeneratedResponse || string(result.Body) != body {
						t.Fatalf("response = %+v, body = %q, want %q", result, result.Body, body)
					}
				})
			}
		})
	}
}

func TestServiceSynthesizesScalarFallbacksFromComposedSchemas(t *testing.T) {
	for _, test := range []struct {
		name, schema, jsonBody, plainBody string
	}{
		{"string", `{type: string, anyOf: [{type: object}, {type: string, const: OK}]}`, `"OK"`, "OK"},
		{"boolean", `{type: boolean, anyOf: [{type: object}, {const: false}]}`, "false", "false"},
		{"scalar conjunction", `{allOf: [{anyOf: [{type: object}, {const: OK}, {const: GO}]}, {type: string}]}`, `"OK"`, "OK"},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkScalarServiceFallback(t, test.schema, test.jsonBody, test.plainBody)
		})
	}
}

func TestServiceSynthesizesNullableBooleanEnumFallbacks(t *testing.T) {
	for _, types := range []string{"[boolean, 'null']", "['null', boolean]"} {
		t.Run(types, func(t *testing.T) {
			checkScalarServiceFallback(t, "{type: "+types+", enum: [false]}", "false", "false")
		})
	}
}

func TestServiceSynthesizesExactNumericFallbacks(t *testing.T) {
	for _, schema := range []string{
		"{type: number, enum: [0.10000000000000001]}",
		"{type: number, const: 0.10000000000000001}",
	} {
		t.Run(schema, func(t *testing.T) {
			checkScalarServiceFallback(t, schema, "0.10000000000000001", "0.10000000000000001")
		})
	}
}

func TestServiceSynthesizesEmptyStrings(t *testing.T) {
	checkScalarServiceFallback(t, "{type: string, maxLength: 0}", `""`, "")
}

func checkScalarServiceFallback(t *testing.T, schema, jsonBody, plainBody string) {
	t.Helper()
	dir := t.TempDir()
	writeGenerationFile(t, dir, "contract.yaml", fmt.Sprintf(`openapi: 3.1.0
info: {title: Fallback, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/json:
              schema: %s
            text/plain:
              schema: %s
`, schema, schema))
	writeGenerationFile(t, dir, "service.yaml", "version: 1\ncontract: contract.yaml\ngeneration: {seed: 42, maxRetries: 0}\n")
	service := loadGenerationService(t, dir)
	defer service.Close()
	for _, test := range []struct{ media, body string }{{"application/json", jsonBody}, {"text/plain", plainBody}} {
		t.Run(test.media, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/sample", nil)
			request.Header.Set("Accept", test.media)
			result := service.EvaluateResponse(request, nil, "", generator.Preference{})
			if result.Err != nil || result.Problem != nil || result.Status != http.StatusOK ||
				result.FallbackSource != generator.GeneratedResponse || string(result.Body) != test.body {
				t.Fatalf("response = %+v, body = %q, want %q", result, result.Body, test.body)
			}
		})
	}
}

func writeGenerationFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const seededContract = `openapi: 3.1.0
info: {title: Seeded samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200':
          description: Sample
          content:
            application/json:
              example: {email: ignored@example.test, uuid: 00000000-0000-0000-0000-000000000000, code: ID-000}
              schema:
                type: object
                required: [email, uuid, code]
                properties:
                  email: {type: string, format: email, example: ignored@example.test}
                  uuid: {type: string, format: uuid}
                  code: {type: string, pattern: '^ID-[0-9]{3}$'}
`

func TestFallbackSharesProcessSeedAcrossServiceLoads(t *testing.T) {
	dir := t.TempDir()
	writeGenerationFile(t, dir, "contract.yaml", seededContract)
	open := func(seed int64) *application.Service {
		t.Helper()
		writeGenerationFile(t, dir, "service.yaml", fmt.Sprintf("version: 1\ncontract: contract.yaml\ngeneration: {seed: %d, ignoreExamples: true}\n", seed))
		s := loadGenerationService(t, dir)
		t.Cleanup(s.Close)
		return s
	}
	initial := open(0)
	configured := open(42)
	reloaded := open(0)
	base := initial.EffectiveGenerationSeed()
	if base == 0 || configured.EffectiveGenerationSeed() != 42 || reloaded.EffectiveGenerationSeed() != base {
		t.Fatalf("effective seeds = %d, %d, %d", base, configured.EffectiveGenerationSeed(), reloaded.EffectiveGenerationSeed())
	}
	if before, after := generatedServiceBody(t, initial), generatedServiceBody(t, reloaded); !bytes.Equal(before, after) {
		t.Fatalf("zero-seed reload changed bytes: %s / %s", before, after)
	}
}

func TestFixedSeedFallbackMatchesAcrossCallsAndProcesses(t *testing.T) {
	dir := t.TempDir()
	writeGenerationFile(t, dir, "contract.yaml", seededContract)
	writeGenerationFile(t, dir, "service.yaml", "version: 1\ncontract: contract.yaml\ngeneration: {seed: 42, ignoreExamples: true}\n")
	service := loadGenerationService(t, dir)
	defer service.Close()
	want := generatedServiceBody(t, service)
	if bytes.Contains(want, []byte("ignored@example.test")) {
		t.Fatalf("example appeared in generated payload: %s", want)
	}
	var calls sync.WaitGroup
	for range 32 {
		calls.Go(func() {
			result := service.EvaluateResponse(httptest.NewRequest(http.MethodGet, "/sample", nil), nil, "", generator.Preference{})
			if result.Err != nil || result.Status != http.StatusOK || !bytes.Equal(result.Body, want) {
				t.Errorf("concurrent generated response = %s, %v, %v", result.Body, result.Err, result.Problem)
			}
		})
	}
	calls.Wait()

	for i := range 3 {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFallbackSeedWorker$")
		cmd.Env = append(os.Environ(), "SPECMOOR_FALLBACK_SEED_WORKER="+dir)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fresh process %d: %v\n%s", i+1, err, output)
		}
		value, found := bytes.CutPrefix(output, []byte("seed-response "))
		actual, _, _ := bytes.Cut(value, []byte("\n"))
		if !found || !bytes.Equal(actual, want) {
			t.Errorf("fresh process %d generated %s, want %s", i+1, output, want)
		}
	}
}

func TestFallbackSeedWorker(t *testing.T) {
	dir := os.Getenv("SPECMOOR_FALLBACK_SEED_WORKER")
	if dir == "" {
		t.Skip("invoked by the fixed-seed process test")
	}
	service := loadGenerationService(t, dir)
	defer service.Close()
	fmt.Printf("seed-response %s\n", generatedServiceBody(t, service))
}

func loadGenerationService(t *testing.T, dir string) *application.Service {
	t.Helper()
	service, err := application.LoadService(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func generatedServiceBody(t *testing.T, service *application.Service) []byte {
	t.Helper()
	result := service.EvaluateResponse(httptest.NewRequest(http.MethodGet, "/sample", nil), nil, "", generator.Preference{})
	if result.Status != 200 || result.Err != nil || result.Problem != nil || result.FallbackSource != generator.GeneratedResponse {
		t.Fatalf("generated result = %+v", result)
	}
	return result.Body
}
