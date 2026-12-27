package commands_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type operationSummaryJSON struct {
	Anchor, ID, Method, Path string
	RuleCount                *int
	Security                 [][]struct{ Type, In, Name string }
	RequestMediaTypes        []string
	ResponseKeys             []string
}

func TestOperationDiscovery(t *testing.T) {
	const contractPath = "openapi/api.yaml"
	t.Run("invalid Rule definitions", func(t *testing.T) {
		dir := copyFlightContract(t)
		installFlightRules(t, dir)
		path := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
		rule := read(t, path)
		write(t, path, strings.Replace(rule, "enabled: true", "enabled: sensitive-fixture-value", 1))

		out, diag := runCLI(t, dir, 0, "inspect", "createBooking", "--format", "json")
		var result operationSummaryJSON
		var fields map[string]json.RawMessage
		decode(t, out, &result)
		decode(t, out, &fields)
		if result.RuleCount != nil || string(fields["ruleCount"]) != "null" || !strings.Contains(diag, "Rule counts") ||
			strings.Contains(out+diag, "sensitive-fixture-value") {
			t.Fatalf("inspect with unavailable count: stdout=%s stderr=%s", out, diag)
		}

		out, diag = runCLI(t, dir, 0, "operations", "--format", "json")
		var list struct{ Operations []map[string]json.RawMessage }
		decode(t, out, &list)
		if len(list.Operations) != 2 || string(list.Operations[0]["ruleCount"]) != "null" ||
			string(list.Operations[1]["ruleCount"]) != "null" || diag == "" {
			t.Fatalf("operations with unavailable counts: stdout=%s stderr=%s", out, diag)
		}

		out, diag = runCLI(t, dir, 0, "inspect", "createBooking", "--contract", contractPath, "--format", "json")
		fields = nil
		decode(t, out, &fields)
		if _, exists := fields["ruleCount"]; exists || diag != "" {
			t.Fatalf("standalone inspect beside invalid Rules: stdout=%s stderr=%s", out, diag)
		}
	})

	t.Run("standalone summary is read-only", func(t *testing.T) {
		dir := copyFlightContract(t)
		root := filepath.Join(dir, contractPath)
		schema := filepath.Join(dir, "openapi", "schemas.json")
		originalRoot, originalSchema := read(t, root), read(t, schema)

		out, diag := runCLI(t, dir, 0, "inspect", "post /bookings", "--contract", contractPath, "--format", "json")
		var result operationSummaryJSON
		var fields map[string]json.RawMessage
		decode(t, out, &result)
		decode(t, out, &fields)
		_, hasCount := fields["ruleCount"]
		if result.Anchor != "createBooking" || result.ID != "createBooking" || result.Method != "POST" || result.Path != "/bookings" ||
			hasCount || len(result.Security) != 1 || len(result.Security[0]) != 1 ||
			result.Security[0][0].Type != "apiKey" || result.Security[0][0].In != "query" || result.Security[0][0].Name != "api_key" ||
			!slices.Equal(result.RequestMediaTypes, []string{"application/json"}) || !slices.Equal(result.ResponseKeys, []string{"200"}) ||
			diag != "" {
			t.Fatalf("standalone inspect: stdout=%s stderr=%s", out, diag)
		}

		out, diag = runCLI(t, dir, 0, "inspect", "createBooking", "--contract", contractPath)
		for _, want := range []string{"createBooking", "POST", "/bookings", "API key (query)", "application/json", "200"} {
			if !strings.Contains(out, want) || diag != "" || strings.Contains(out, "Rules") {
				t.Fatalf("standalone text missing %q or has diagnostics/count: stdout=%s stderr=%s", want, out, diag)
			}
		}
		if read(t, root) != originalRoot || read(t, schema) != originalSchema {
			t.Fatal("discovery modified the Contract or its local reference")
		}
		if _, err := os.Stat(filepath.Join(dir, ".specmoor")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("standalone discovery created local state: %v", err)
		}
	})

	t.Run("count bound definitions only", func(t *testing.T) {
		dir := copyFlightContract(t)
		installFlightRules(t, dir)
		if err := os.Remove(filepath.Join(dir, ".specmoor", "fixtures", "booking-confirmed.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, ".specmoor", "fixtures")); err != nil {
			t.Fatal(err)
		}
		rules := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
		write(t, rules, read(t, rules)+`  - id: disabled-by-alias
    enabled: false
    method: POST
    path: /bookings
    response: {status: 200}
  - id: orphaned
    enabled: false
    operationId: missing
    response: {status: 200}
`)
		out, diag := runCLI(t, filepath.Join(dir, "openapi"), 0, "operations", "--format", "json")
		var list struct{ Operations []operationSummaryJSON }
		decode(t, out, &list)
		if len(list.Operations) != 2 || list.Operations[0].Anchor != "createBooking" || list.Operations[1].Anchor != "getStatus" ||
			list.Operations[0].RuleCount == nil || *list.Operations[0].RuleCount != 2 ||
			list.Operations[1].RuleCount == nil || *list.Operations[1].RuleCount != 0 || diag != "" {
			t.Fatalf("operations with valid definitions and absent Fixture: stdout=%s stderr=%s", out, diag)
		}

		out, diag = runCLI(t, dir, 0, "--config", ".specmoor", "inspect", "getStatus", "--format", "json")
		var result operationSummaryJSON
		decode(t, out, &result)
		if result.RuleCount == nil || *result.RuleCount != 0 || diag != "" {
			t.Fatalf("explicit Service inspect: stdout=%s stderr=%s", out, diag)
		}
		if _, err := os.Stat(filepath.Join(dir, ".specmoor", ".local")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Service discovery created local state: %v", err)
		}
	})

	t.Run("3.1 local references and security", func(t *testing.T) {
		dir := copyFlightContract(t)
		write(t, filepath.Join(dir, "openapi", "request.yaml"), `content:
  text/plain:
    schema: {type: string}
  application/json:
    schema: {type: object}
`)
		write(t, filepath.Join(dir, contractPath), `openapi: 3.1.0
info: {title: Discovery, version: '1'}
security:
  - queryKey: []
  - {}
components:
  securitySchemes:
    queryKey: {type: apiKey, in: query, name: api_key}
paths:
  /z:
    get:
      security: []
      responses:
        '204': {description: No content}
  /a:
    post:
      requestBody:
        $ref: './request.yaml'
      responses:
        default: {description: Default}
        '2XX': {description: Success}
        '200': {description: OK}
    get:
      responses:
        '200': {description: OK}
`)
		out, diag := runCLI(t, dir, 0, "operations", "--contract", contractPath, "--format", "json")
		var list struct{ Operations []operationSummaryJSON }
		decode(t, out, &list)
		var anchors []string
		for _, op := range list.Operations {
			anchors = append(anchors, op.Anchor)
		}
		if !slices.Equal(anchors, []string{"GET /a", "POST /a", "GET /z"}) || diag != "" {
			t.Fatalf("path and method ordering: stdout=%s stderr=%s", out, diag)
		}

		out, diag = runCLI(t, dir, 0, "inspect", "post /a", "--contract", contractPath, "--format", "json")
		var result operationSummaryJSON
		var fields map[string]json.RawMessage
		decode(t, out, &result)
		decode(t, out, &fields)
		if result.Anchor != "POST /a" || fields["id"] != nil || len(result.Security) != 2 || len(result.Security[0]) != 1 ||
			result.Security[0][0].Name != "api_key" || result.Security[1] == nil || len(result.Security[1]) != 0 ||
			!slices.Equal(result.RequestMediaTypes, []string{"text/plain", "application/json"}) ||
			!slices.Equal(result.ResponseKeys, []string{"200", "2XX", "default"}) || diag != "" {
			t.Fatalf("ID-less inspection and inherited security: stdout=%s stderr=%s", out, diag)
		}
		out, diag = runCLI(t, dir, 0, "inspect", "GET /z", "--contract", contractPath, "--format", "json")
		result = operationSummaryJSON{}
		decode(t, out, &result)
		if result.Security == nil || len(result.Security) != 0 || result.RequestMediaTypes == nil ||
			len(result.RequestMediaTypes) != 0 || diag != "" {
			t.Fatalf("explicitly cleared security: stdout=%s stderr=%s", out, diag)
		}

		write(t, filepath.Join(dir, "openapi", "empty.yaml"), "openapi: 3.1.0\ninfo: {title: Empty, version: '1'}\npaths: {}\n")
		out, diag = runCLI(t, dir, 0, "operations", "--contract", "openapi/empty.yaml", "--format", "json")
		list.Operations = nil
		decode(t, out, &list)
		if list.Operations == nil || len(list.Operations) != 0 || diag != "" {
			t.Fatalf("empty Operations array: stdout=%s stderr=%s", out, diag)
		}
	})

	t.Run("invalid arguments and remote references", func(t *testing.T) {
		dir := copyFlightContract(t)
		for _, test := range []struct {
			name       string
			args       []string
			diagnostic string
		}{
			{"conflicting selectors", []string{"--config", ".specmoor", "operations", "--contract", contractPath}, "--config"},
			{"explicit blank config conflict", []string{"inspect", "createBooking", "--config=", "--contract", contractPath}, "--config"},
			{"blank config", []string{"operations", "--config="}, "--config"},
			{"blank Contract", []string{"operations", "--contract="}, "--contract"},
			{"unquoted alias", []string{"inspect", "POST", "/bookings", "--contract", contractPath}, "arg"},
			{"unknown anchor", []string{"inspect", "unknown", "--contract", contractPath}, "unknown Operation"},
			{"unknown format", []string{"operations", "--contract", "missing.yaml", "--format", "yaml"}, "--format"},
		} {
			t.Run(test.name, func(t *testing.T) {
				out, diag := runCLI(t, dir, 2, test.args...)
				if out != "" || !strings.Contains(diag, test.diagnostic) {
					t.Fatalf("stdout=%s stderr=%s", out, diag)
				}
			})
		}
		path := filepath.Join(dir, contractPath)
		write(t, path, strings.ReplaceAll(read(t, path), "./schemas.json", "https://example.invalid/schemas.json"))
		out, diag := runCLI(t, dir, 2, "operations", "--contract", contractPath)
		if out != "" || !strings.Contains(diag, "could not load Contract") {
			t.Fatalf("remote reference: stdout=%s stderr=%s", out, diag)
		}
	})

	t.Run("validate only the selected Service", func(t *testing.T) {
		dir := copyFlightContract(t)
		installFlightRules(t, dir)
		path := filepath.Join(dir, ".specmoor", "service.yaml")
		original := read(t, path)
		for _, test := range []struct {
			name, contents, diagnostic string
		}{
			{"invalid YAML", "contract: [", "Service configuration"},
			{"duplicate override aliases", original + "  'POST /bookings': {validationMode: warning}\n", "both resolve to"},
		} {
			t.Run(test.name, func(t *testing.T) {
				write(t, path, test.contents)
				out, diag := runCLI(t, dir, 2, "inspect", "createBooking")
				if out != "" || !strings.Contains(diag, test.diagnostic) {
					t.Fatalf("selected broken Service: stdout=%s stderr=%s", out, diag)
				}
				out, diag = runCLI(t, dir, 0, "inspect", "createBooking", "--contract", contractPath)
				if !strings.Contains(out, "createBooking") || diag != "" {
					t.Fatalf("standalone beside broken Service: stdout=%s stderr=%s", out, diag)
				}
			})
		}

		write(t, path, original+"  missing: {validationMode: warning}\n")
		out, diag := runCLI(t, dir, 0, "inspect", "createBooking")
		if !strings.Contains(out, "createBooking") || !strings.Contains(diag, "unresolved Operation override") {
			t.Fatalf("unresolved Service override: stdout=%s stderr=%s", out, diag)
		}
	})
}
