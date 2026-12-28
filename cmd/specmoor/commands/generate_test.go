package commands_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type generatedReport struct {
	OperationAnchor string          `json:"operationAnchor"`
	Status          int             `json:"status"`
	ContentType     string          `json:"contentType"`
	Source          string          `json:"source"`
	Body            json.RawMessage `json:"body"`
	BodyEncoding    string          `json:"bodyEncoding"`
	Seed            *int64          `json:"seed"`
}

func TestGenerationSources(t *testing.T) {
	for _, fixture := range []struct {
		name, example, exampleBody string
		invalid                    bool
	}{
		{"missing", "", "", false},
		{"singular", "              example: example\n", `"example"`, false},
		{"named", "              examples: {zeta: {value: ready}, alpha: {value: example}}\n", `"example"`, false},
		{"singular before named", "              example: ready\n              examples: {alpha: {value: example}}\n", `"ready"`, false},
		{"invalid", "              example: private-example-value\n", "", true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			dir := copyFlightContract(t)
			installFlightRules(t, dir)
			path := filepath.Join(dir, "openapi", "api.yaml")
			original := strings.Replace(read(t, path), "              example: example\n", fixture.example, 1)
			write(t, path, original)
			servicePath := filepath.Join(dir, ".specmoor", "service.yaml")
			service := read(t, servicePath)
			for _, setting := range []struct {
				name, value string
				ignore      bool
			}{{"examples enabled", "false", false}, {"examples ignored", "true", true}} {
				t.Run(setting.name, func(t *testing.T) {
					write(t, servicePath, strings.Replace(service, "ignoreExamples: true", "ignoreExamples: "+setting.value, 1))
					for _, source := range []string{"auto", "example", "schema"} {
						t.Run(source, func(t *testing.T) {
							args := []string{"generate", "GET /status", "--source", source, "--format", "json"}
							if source == "example" && fixture.exampleBody == "" {
								out, diag := runCLI(t, dir, 1, args...)
								want := "example"
								if fixture.invalid {
									want = "Contract"
								}
								if out != "" || !strings.Contains(diag, want) || strings.Contains(diag, "private-example-value") {
									t.Fatalf("stdout=%q stderr=%q", out, diag)
								}
								return
							}
							out, diag := runCLI(t, dir, 0, args...)
							var got generatedReport
							decode(t, out, &got)
							if got.OperationAnchor != "getStatus" || got.Status != 200 || got.ContentType != "application/json" {
								t.Fatalf("metadata = %+v", got)
							}
							if source == "example" || source == "auto" && !setting.ignore && fixture.exampleBody != "" {
								if got.Source != "example" || string(got.Body) != fixture.exampleBody || got.Seed != nil || diag != "" {
									t.Fatalf("stdout=%q stderr=%q", out, diag)
								}
								return
							}
							if got.Source != "schema" || (string(got.Body) != `"ready"` && string(got.Body) != `"example"`) || got.Seed == nil || *got.Seed != 42 {
								t.Fatalf("stdout=%q stderr=%q", out, diag)
							}
							wantWarning := source == "auto" && fixture.invalid && !setting.ignore
							if (diag != "") != wantWarning || strings.Contains(diag, "private-example-value") {
								t.Fatalf("stdout=%q stderr=%q, want warning=%v", out, diag, wantWarning)
							}
						})
					}
				})
			}
			if got := read(t, path); got != original {
				t.Fatal("generation modified the Contract")
			}
		})
	}
}

func TestGenerationSourcesIsolationAndSeed(t *testing.T) {
	dir := copyFlightContract(t)
	api := filepath.Join(dir, "openapi", "api.yaml")
	original := read(t, api)
	service := filepath.Join(dir, ".specmoor", "service.yaml")
	write(t, service, "[")
	out, diag := runCLI(t, dir, 0, "generate", "getStatus", "--contract", "openapi/api.yaml")
	if out != `"example"` || diag != "" {
		t.Fatalf("stdout=%q stderr=%q", out, diag)
	}

	write(t, api, strings.Replace(original, "example: example", "example: private-example-value", 1))
	out, diag = runCLI(t, dir, 0, "generate", "getStatus", "--contract", "openapi/api.yaml", "--seed", "42", "--format", "json")
	if !strings.Contains(out, `"source":"schema"`) || diag == "" {
		t.Fatal(out, diag)
	}
	for _, source := range []struct {
		flag string
		code int
	}{{"example", 1}, {"schema", 0}} {
		out, diag := runCLI(t, dir, source.code, "generate", "getStatus", "--contract", "openapi/api.yaml", "--source", source.flag)
		if source.code == 1 && (out != "" || diag == "" || strings.Contains(diag, "private-example-value")) ||
			source.code == 0 && (out != `"example"` && out != `"ready"` || diag != "") {
			t.Fatalf("source=%s stdout=%q stderr=%q", source.flag, out, diag)
		}
	}

	installFlightRules(t, dir)
	write(t, filepath.Join(dir, ".specmoor", "rules", "bookings.yaml"), "[")
	flags := []string{"--config", ".specmoor", "generate", "createBooking", "--source", "schema", "--seed", "137", "--format", "json"}
	first, firstDiag := runCLI(t, dir, 0, flags...)
	second, secondDiag := runCLI(t, dir, 0, flags...)
	var got generatedReport
	decode(t, first, &got)
	if first != second || firstDiag != "" || secondDiag != "" || got.Seed == nil || *got.Seed != 137 || got.Source != "schema" {
		t.Fatalf("first=%q stderr=%q second=%q stderr=%q", first, firstDiag, second, secondDiag)
	}

	out, diag = runCLI(t, dir, 0, "generate", "createBooking", "--seed", "0", "--format", "json")
	var zeroOverride generatedReport
	decode(t, out, &zeroOverride)
	if zeroOverride.Source != "schema" || zeroOverride.Seed == nil || *zeroOverride.Seed == 0 || *zeroOverride.Seed == 42 || diag != "" {
		t.Fatalf("stdout=%q stderr=%q", out, diag)
	}
	if _, err := os.Stat(filepath.Join(dir, ".specmoor", ".local")); !os.IsNotExist(err) {
		t.Fatalf("generation created local runtime state: %v", err)
	}
}

func TestGenerationSourcesUnencodableExamples(t *testing.T) {
	for _, fixture := range []struct {
		name, examples string
		invalid        bool
	}{
		{
			name: "invalid singular before valid named",
			examples: `              example: [incompatible]
              examples:
                alpha: {value: later}
`,
			invalid: true,
		},
		{
			name: "invalid first named before valid named",
			examples: `              examples:
                zeta: {value: later}
                alpha: {value: [incompatible]}
`,
			invalid: true,
		},
		{
			name: "absent external value before valid named",
			examples: `              examples:
                alpha: {externalValue: absent-example.txt}
                zeta: {value: later}
`,
		},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			dir := copyFlightContract(t)
			write(t, filepath.Join(dir, "openapi", "api.yaml"), `openapi: 3.1.0
info: {title: Text generation, version: '1'}
paths:
  /item:
    get:
      responses:
        '200':
          description: Example order
          content:
            text/plain:
              schema: {type: string, enum: [generated, later], default: generated}
`+fixture.examples)
			for _, source := range []string{"auto", "example", "schema"} {
				t.Run(source, func(t *testing.T) {
					args := []string{"generate", "GET /item", "--contract", "openapi/api.yaml", "--source", source, "--seed", "42", "--format", "json"}
					if fixture.invalid && source == "example" {
						out, diag := runCLI(t, dir, 1, args...)
						if out != "" || !strings.Contains(diag, "example") || strings.Contains(diag, "incompatible") {
							t.Fatalf("stdout=%q stderr=%q", out, diag)
						}
						return
					}
					out, diag := runCLI(t, dir, 0, args...)
					var got generatedReport
					decode(t, out, &got)
					wantSource := "example"
					if fixture.invalid || source == "schema" {
						wantSource = "schema"
					}
					warn := fixture.invalid && source == "auto"
					if got.Source != wantSource || (diag != "") != warn || strings.Contains(diag, "incompatible") {
						t.Fatalf("stdout=%q stderr=%q", out, diag)
					}
					if wantSource == "example" && string(got.Body) != `"later"` {
						t.Fatalf("stdout=%q, want inline named example", out)
					}
				})
			}
		})
	}
}

func TestGenerationSourcesResponses(t *testing.T) {
	for _, test := range []struct {
		name, responses, status, source string
		code, wantStatus                int
		wantMedia, wantSource, wantBody string
		wantEncoding, diagnostic        string
		requiredHeader                  string
	}{
		{name: "only range needs status", responses: "{'4XX': {description: error}}", code: 1, diagnostic: "status"},
		{name: "explicit matches range", responses: "{'4XX': {description: error}}", status: "404", wantStatus: 404, wantSource: "empty", wantBody: "null"},
		{name: "zero-padded status is decimal", responses: "{'4XX': {description: error}}", status: "0404", wantStatus: 404, wantSource: "empty", wantBody: "null"},
		{name: "exact wins over range", responses: "{'400': {description: exact}, '4XX': {description: range, content: {application/json: {example: 4}}}}", status: "400", wantStatus: 400, wantSource: "empty", wantBody: "null"},
		{name: "range wins over default", responses: "{default: {description: default}, '5XX': {description: range, content: {application/json: {example: 5}}}}", status: "503", wantStatus: 503, wantMedia: "application/json", wantSource: "example", wantBody: "5"},
		{name: "default preserves wire status", responses: "{default: {description: default}}", status: "503", wantStatus: 503, wantSource: "empty", wantBody: "null"},
		{name: "automatic success range", responses: "{'2XX': {description: range}, '418': {description: error}}", wantStatus: 200, wantSource: "empty", wantBody: "null"},
		{name: "lowest exact success wins", responses: "{'201': {description: success}, '203': {description: later}, '2XX': {description: range}, default: {description: default}}", wantStatus: 201, wantSource: "empty", wantBody: "null"},
		{name: "default precedes errors", responses: "{default: {description: default}, '404': {description: error}}", wantStatus: 200, wantSource: "empty", wantBody: "null"},
		{name: "lowest remaining exact status", responses: "{'101': {description: informational}, '418': {description: error}, '503': {description: later}}", wantStatus: 418, wantSource: "empty", wantBody: "null"},
		{name: "no final status", responses: "{'101': {description: informational}}", code: 1, diagnostic: "status"},
		{name: "undeclared status fails", responses: "{'200': {description: ok}}", status: "503", code: 1, diagnostic: "503"},
		{name: "204 ignores Content", responses: "{'204': {description: empty, content: {application/json: {example: 10}}}}", source: "schema", wantStatus: 204, wantSource: "empty", wantBody: "null"},
		{name: "204 example fails", responses: "{'204': {description: empty}}", source: "example", code: 1, diagnostic: "example"},
		{name: "empty response validates required header", responses: "{'204': {description: empty, headers: {X-Required: {required: true, schema: {type: string}}}}}", code: 1, diagnostic: "X-Required"},
		{name: "schema validates required header", responses: "{'200': {description: required header, headers: {X-Required: {required: true, schema: {type: string}}}, content: {application/json: {schema: {type: integer, const: 1}}}}}", code: 1, diagnostic: "X-Required"},
		{name: "unsupported synthesis", responses: "{'200': {description: binary, content: {application/octet-stream: {schema: {type: string}}}}}", code: 1, diagnostic: "unsupported"},
		{
			name: "unsupported schema synthesis validates response headers", source: "schema", code: 1,
			responses:  "{'200': {description: binary, headers: {X-Required: {required: true, schema: {type: string}}}, content: {application/octet-stream: {schema: {type: string}}}}}",
			diagnostic: "unsupported", requiredHeader: "X-Required",
		},
		{
			name: "example failure retains required header when rendering is unsupported", code: 1,
			responses:  "{'200': {description: binary, headers: {X-Required: {required: true, schema: {type: string}}}, content: {application/octet-stream: {example: present}}}}",
			diagnostic: "unsupported", requiredHeader: "X-Required",
		},
		{
			name: "unencodable example retains required header when rendering is unsupported", code: 1,
			responses:  "{'200': {description: binary, headers: {X-Required: {required: true, schema: {type: string}}}, content: {application/octet-stream: {example: [invalid]}}}}",
			diagnostic: "unsupported", requiredHeader: "X-Required",
		},
		{
			name: "unencodable explicit example validates response headers", source: "example", code: 1,
			responses:  "{'200': {description: binary, headers: {X-Required: {required: true, schema: {type: string}}}, content: {application/octet-stream: {example: [invalid]}}}}",
			diagnostic: "cannot be encoded", requiredHeader: "X-Required",
		},
		{name: "example validation cannot execute", responses: "{'200': {description: invalid schema, content: {application/json: {schema: {type: string, pattern: '['}, example: present}}}}", code: 2, diagnostic: "response validation"},
		{name: "schema validation cannot execute", responses: "{'200': {description: invalid schema, content: {application/json: {schema: {type: string, pattern: '['}}}}}", source: "schema", code: 2, diagnostic: "response validation"},
		{name: "impossible synthesis", responses: "{'200': {description: impossible, content: {application/json: {schema: {type: integer, minimum: 5, maximum: 3}}}}}", code: 1, diagnostic: "could not be generated"},
		{
			name: "exhausted schema rendering validates response headers", source: "schema", code: 1,
			responses:  "{'200': {description: impossible, headers: {X-Required: {required: true, schema: {type: string}}}, content: {application/json: {schema: {type: integer, minimum: 5, maximum: 3}}}}}",
			diagnostic: "could not be generated", requiredHeader: "X-Required",
		},
		{name: "JSON null", responses: "{'200': {description: nullable, content: {application/json: {schema: {type: 'null'}, example: null}}}}", wantStatus: 200, wantMedia: "application/json", wantSource: "example", wantBody: "null"},
		{name: "JSON array preserves large integers", responses: "{'200': {description: array, content: {application/json: {example: [9007199254740993]}}}}", wantStatus: 200, wantMedia: "application/json", wantSource: "example", wantBody: "[9007199254740993]"},
		{name: "JSON synthesis preserves large integer", responses: "{'200': {description: integer, content: {application/vnd.test+json: {schema: {type: integer, const: 9007199254740993}}}}}", wantStatus: 200, wantMedia: "application/vnd.test+json", wantSource: "schema", wantBody: "9007199254740993"},
		{name: "JSON is preferred without Accept", responses: "{'200': {description: media, content: {text/plain: {example: text}, application/vnd.test+json: {example: 5}, application/json: {example: 42}}}}", wantStatus: 200, wantMedia: "application/json", wantSource: "example", wantBody: "42"},
		{name: "text", responses: "{'200': {description: text, content: {text/plain: {example: ready}}}}", wantStatus: 200, wantMedia: "text/plain", wantSource: "example", wantBody: `"ready"`},
		{name: "binary", responses: `{'200': {description: binary, content: {application/octet-stream: {example: "\0\x01"}}}}`, wantStatus: 200, wantMedia: "application/octet-stream", wantSource: "example", wantBody: `"AAE="`, wantEncoding: "base64"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := copyFlightContract(t)
			write(t, filepath.Join(dir, "openapi", "api.yaml"), "openapi: 3.1.0\ninfo: {title: Generation, version: '1'}\npaths:\n  /item:\n    get:\n      responses: "+test.responses+"\n")
			args := []string{"generate", "GET /item", "--contract", "openapi/api.yaml", "--format", "json"}
			if test.status != "" {
				args = append(args, "--status", test.status)
			}
			if test.source != "" {
				args = append(args, "--source", test.source)
			}
			out, diag := runCLI(t, dir, test.code, args...)
			if test.code != 0 {
				if out != "" || !strings.Contains(diag, test.diagnostic) ||
					test.requiredHeader != "" && strings.Count(diag, test.requiredHeader) != 1 {
					t.Fatalf("stdout=%q stderr=%q", out, diag)
				}
				return
			}
			var got generatedReport
			decode(t, out, &got)
			if got.OperationAnchor != "GET /item" || got.Status != test.wantStatus || got.ContentType != test.wantMedia ||
				got.Source != test.wantSource || string(got.Body) != test.wantBody || got.BodyEncoding != test.wantEncoding ||
				(got.Seed != nil) != (got.Source == "schema") || diag != "" {
				t.Fatalf("stdout=%q stderr=%q", out, diag)
			}
			if got.Source == "empty" {
				raw, diag := runCLI(t, dir, 0, append(args, "--format", "raw")...)
				if raw != "" || diag != "" {
					t.Fatalf("bodyless response stdout=%q stderr=%q", raw, diag)
				}
			}
		})
	}
}

func TestGenerationSourcesRejectsUsage(t *testing.T) {
	dir := copyFlightContract(t)
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"zero status", []string{"--status", "0"}, "--status"},
		{"informational status", []string{"--status", "199"}, "--status"},
		{"out-of-range status", []string{"--status", "600"}, "--status"},
		{"zero-padded out-of-range status", []string{"--status", "0600"}, "--status"},
		{"hexadecimal status", []string{"--status", "0xc8"}, "--status"},
		{"malformed status", []string{"--status", "abc"}, "--status"},
		{"malformed seed", []string{"--seed", "abc"}, "--seed"},
		{"unknown source", []string{"--source", "other"}, "--source"},
		{"unknown format", []string{"--format", "text"}, "--format"},
		{"batch flag", []string{"--count", "2"}, "--count"},
		{"conflicting selectors", []string{"--config", ".specmoor"}, "cannot be used together"},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"generate", "getStatus", "--contract", "unreadable"}, test.args...)
			out, diag := runCLI(t, dir, 2, args...)
			if out != "" || !strings.Contains(diag, test.want) {
				t.Fatalf("stdout=%q stderr=%q", out, diag)
			}
		})
	}
	out, diag := runCLI(t, dir, 2, "generate", "unknown", "--contract", "openapi/api.yaml")
	if out != "" || !strings.Contains(diag, "unknown Operation") {
		t.Fatalf("stdout=%q stderr=%q", out, diag)
	}
}
