package commands_test

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type offlineReport struct {
	Passed          bool
	OperationAnchor string
	Violations      []offlineFinding
	Problem         *struct {
		Status int
		Type   string
	}
}

type offlineFinding struct {
	Kind, Direction, ParameterName string
}

func TestOfflineValidation(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	servicePath := filepath.Join(dir, ".specmoor", "service.yaml")
	service := strings.Replace(read(t, servicePath), "mode: warning", "mode: warning\n  security: off", 1)
	service = strings.Replace(service, "validationMode: strict", "validationMode: disabled", 1)
	write(t, servicePath, service)
	rulePath := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
	write(t, rulePath, strings.Replace(read(t, rulePath), "validationMode: strict", "validationMode: disabled", 1))

	out, _ := runCLI(t, dir, 1, "validate-request", "POST", "/bookings", "--header", "Content-Type: application/json", "--body", `{"flight":"SM101"}`, "--format", "json")
	if !strings.Contains(out, `"passed":false`) {
		t.Fatal(out)
	}
	checkOfflineReport(t, out, false, "createBooking", 401, "credential")

	requestArgs := []string{"validate-request", "POST", "/bookings", "--header", "Content-Type: application/json"}
	response := []string{"validate-response", "createBooking", "--status", "200", "--header", "Content-Type: application/json"}
	for _, tc := range []struct {
		name, kind   string
		args         []string
		code, status int
	}{
		{name: "valid booking", args: append(slices.Clone(requestArgs), "--query", "api_key=demo", "--body", `{"flight":"SM101"}`)},
		{name: "skip credential presence", args: append(slices.Clone(requestArgs), "--skip-security", "--body", `{"flight":"SM101"}`)},
		{name: "missing flight", args: append(slices.Clone(requestArgs), "--skip-security", "--body", "{}"), code: 1, status: 400, kind: "body"},
		{name: "safe request findings", args: append(slices.Clone(requestArgs), "--query", "api_key=offline-secret", "--header", "Authorization: Bearer offline-secret", "--body", "{}"), code: 1, status: 400, kind: "body"},
		{name: "absent body", args: append(slices.Clone(requestArgs), "--skip-security"), code: 1, status: 400, kind: "body"},
		{name: "absent content type", args: []string{"validate-request", "POST", "/bookings", "--skip-security", "--body", `{"flight":"SM101"}`}, code: 1, status: 415, kind: "media-type"},
		{name: "valid request media parameters", args: []string{"validate-request", "POST", "/bookings", "--skip-security", "--header", `Content-Type: application/json; charset="utf-8"`, "--body", `{"flight":"SM101"}`}},
		{name: "unsupported request media", args: []string{"validate-request", "POST", "/bookings", "--skip-security", "--header", "Content-Type: text/plain", "--body", `{"flight":"SM101"}`}, code: 1, status: 415, kind: "media-type"},
		{name: "no Accept negotiation", args: append(slices.Clone(requestArgs), "--skip-security", "--header", "Accept: image/png", "--body", `{"flight":"SM101"}`)},
		{name: "confirmed response", args: append(slices.Clone(response), "--body", `{"status":"confirmed"}`)},
		{name: "invalid response enum", args: append(slices.Clone(response), "--body", `{"status":"offline-secret"}`), code: 1, status: 500, kind: "body"},
		{name: "undeclared status", args: []string{"validate-response", "createBooking", "--status", "201"}, code: 1, status: 500, kind: "status"},
		{name: "unsupported response media", args: []string{"validate-response", "createBooking", "--status", "200", "--header", "Content-Type: offline-secret", "--body", "offline-secret"}, code: 1, status: 500, kind: "media-type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, diag := runCLI(t, dir, tc.code, append(tc.args, "--format", "json")...)
			checkOfflineReport(t, out, tc.code == 0, "createBooking", tc.status, tc.kind)
			if diag != "" || strings.Contains(out, "offline-secret") {
				t.Fatalf("stdout=%q stderr=%q", out, diag)
			}
		})
	}

	t.Run("live policy and Reconciliation", func(t *testing.T) {
		runCLI(t, dir, 0, "validate")
		server := startCLI(t, dir, "--port", "0", "--watch=false")
		address := server.event(t, "listener-ready").Address
		requestBody, _ := request(t, "POST", address, "/bookings", "{}", 200)
		if strings.TrimSpace(requestBody) != `{"status":"confirmed"}` {
			t.Fatalf("live disabled mode: %s", requestBody)
		}
	})

	t.Run("independent requirements and malformed Rules", func(t *testing.T) {
		path := filepath.Join(dir, "openapi", "api.yaml")
		edited := strings.Replace(read(t, path), "      requestBody:", `      parameters:
        - {name: cabin, in: query, required: true, schema: {type: string}}
      requestBody:`, 1)
		edited = strings.Replace(edited, "          description: Booking status", `          description: Booking status
          headers:
            X-Booking: {required: true, schema: {type: string}}`, 1)
		write(t, path, edited)
		write(t, filepath.Join(dir, ".specmoor", "rules", "malformed.yaml"), "rules: [\n")

		out, _ := runCLI(t, dir, 1, append(slices.Clone(requestArgs), "--skip-security", "--body", `{"flight":"SM101"}`, "--format", "json")...)
		checkOfflineReport(t, out, false, "createBooking", 400, "parameter")
		var report offlineReport
		decode(t, out, &report)
		if len(report.Violations) != 1 || report.Violations[0].ParameterName != "cabin" {
			t.Fatalf("expected a finding for the required query parameter: %s", out)
		}
		out, diag := runCLI(t, dir, 0, append(slices.Clone(requestArgs), "--skip-security", "--query", "cabin=economy", "--body", `{"flight":"SM101"}`)...)
		if !strings.Contains(out, "createBooking") || diag != "" {
			t.Fatalf("text report stdout=%q stderr=%q", out, diag)
		}
		out, _ = runCLI(t, dir, 1, append(slices.Clone(response), "--body", `{"status":"confirmed"}`, "--format", "json")...)
		checkOfflineReport(t, out, false, "createBooking", 500, "parameter")
		out, _ = runCLI(t, dir, 0, "validate-response", "POST /bookings", "--status", "200", "--header", "X-Booking: BR01", "--header", "Content-Type: application/json", "--body", `{"status":"confirmed"}`, "--config", ".specmoor", "--format", "json")
		checkOfflineReport(t, out, true, "createBooking", 0, "")
		runCLI(t, dir, 2, "validate")
	})
}

func TestOfflineValidationRequestTarget(t *testing.T) {
	dir := copyFlightContract(t)
	path := filepath.Join(dir, "openapi", "api.yaml")
	write(t, path, strings.Replace(read(t, path), "components:\n", `  /lookup/{segment}:
    get:
      parameters:
        - name: segment
          in: path
          required: true
          schema: {type: string, enum: [first/second]}
        - name: tag
          in: query
          required: true
          schema: {type: array, minItems: 2, maxItems: 2, items: {type: string, enum: ['first,second', third]}}
        - name: X-Number
          in: header
          required: true
          schema: {type: array, minItems: 2, maxItems: 2, items: {type: integer}}
        - name: X-Filter
          in: header
          required: true
          content:
            application/json:
              schema: {type: string, enum: ['first,second']}
      responses: {'204': {description: OK}}
components:
`, 1))
	args := []string{"--contract", "openapi/api.yaml", "--format", "json"}
	out, _ := runCLI(t, dir, 0, append([]string{"validate-request", "GET", "/lookup/first%2Fsecond",
		"--query", "tag=first,second", "--query", "tag=third", "--header", "X-Number: 1", "--header", "x-number: 2",
		"--header", `X-Filter: "first,second"`}, args...)...)
	checkOfflineReport(t, out, true, "GET /lookup/{segment}", 0, "")
	out, _ = runCLI(t, dir, 0, append([]string{"validate-response", "GET /lookup/{segment}", "--status", "204"}, args...)...)
	checkOfflineReport(t, out, true, "GET /lookup/{segment}", 0, "")
	if _, err := os.Stat(filepath.Join(dir, ".specmoor")); !os.IsNotExist(err) {
		t.Fatalf("unexpected Service state after standalone validation: %v", err)
	}

	for _, tc := range []struct {
		method, path, slug string
		status             int
	}{
		{"GET", "/offline-secret", "/operation-not-found", 404},
		{"DELETE", "/lookup/first%2fsecond", "/method-not-allowed", 405},
	} {
		t.Run(tc.slug[1:], func(t *testing.T) {
			out, _ := runCLI(t, dir, 1, append([]string{"validate-request", tc.method, tc.path}, args...)...)
			checkOfflineReport(t, out, false, "", tc.status, "")
			if !strings.Contains(out, tc.slug) || strings.Contains(out, "offline-secret") {
				t.Fatal(out)
			}
		})
	}
}

func TestOfflineValidationBodySources(t *testing.T) {
	dir := copyFlightContract(t)
	args := []string{"validate-request", "POST", "/bookings", "--contract", "openapi/api.yaml",
		"--skip-security", "--header", "Content-Type: application/json", "--format", "json", "--body"}
	invalid := `{"flight":9,"untested":"offline-secret"}`
	literal, _ := runCLI(t, dir, 1, append(slices.Clone(args), invalid)...)
	checkOfflineReport(t, literal, false, "createBooking", 400, "body")
	write(t, filepath.Join(dir, "message.json"), invalid)
	fromFile, _ := runCLI(t, dir, 1, append(slices.Clone(args), "@message.json")...)
	fromStdin, _ := runCLIInput(t, dir, strings.NewReader(invalid), 1, append(slices.Clone(args), "-")...)
	if literal != fromFile || literal != fromStdin || strings.Contains(literal, "offline-secret") {
		t.Fatalf("literal=%q file=%q stdin=%q", literal, fromFile, fromStdin)
	}

	valid := `{"flight":"SM101"}`
	const limit = 10 * 1024 * 1024
	stdin := io.MultiReader(strings.NewReader(valid), strings.NewReader(strings.Repeat(" ", limit-len(valid))))
	out, _ := runCLIInput(t, dir, stdin, 0, append(slices.Clone(args), "-")...)
	checkOfflineReport(t, out, true, "createBooking", 0, "")
	stdin = io.MultiReader(strings.NewReader(strings.Repeat(" ", limit+1-len(valid))), strings.NewReader(valid))
	out, diag := runCLIInput(t, dir, stdin, 2, append(slices.Clone(args), "-")...)
	if out != "" || !strings.Contains(diag, "10 MiB") || strings.Contains(diag, valid) {
		t.Fatalf("limit diagnostic stdout=%q stderr=%q", out, diag)
	}
	path := filepath.Join(dir, "openapi", "api.yaml")
	write(t, path, strings.Replace(read(t, path), "  /status:", `        '202':
          description: Raw text status
          content:
            text/plain:
              schema: {type: string, enum: ['-', '@offline-secret']}
  /status:`, 1))
	for _, body := range []string{"-", "@offline-secret"} {
		t.Run("literal stdin "+body[:1], func(t *testing.T) {
			out, _ := runCLIInput(t, dir, strings.NewReader(body), 0, "validate-response", "createBooking",
				"--contract", "openapi/api.yaml", "--status", "202", "--header", "Content-Type: text/plain", "--body", "-", "--format", "json")
			checkOfflineReport(t, out, true, "createBooking", 0, "")
			if strings.Contains(out, "offline-secret") {
				t.Fatal(out)
			}
		})
	}
}

func TestOfflineValidationUsageErrors(t *testing.T) {
	dir := copyFlightContract(t)
	requestArgs := []string{"validate-request", "POST", "/bookings", "--contract", "openapi/api.yaml"}
	response := []string{"validate-response", "createBooking", "--contract", "openapi/api.yaml"}
	for _, tc := range []struct {
		name, clue string
		args       []string
	}{
		{"network URL", "path", []string{"validate-request", "POST", "https://host.invalid/offline-secret"}},
		{"network path", "path", []string{"validate-request", "POST", "//host.invalid/offline-secret"}},
		{"embedded query", "path", []string{"validate-request", "POST", "/bookings?api_key=offline-secret"}},
		{"embedded fragment", "path", []string{"validate-request", "POST", "/bookings#offline-secret"}},
		{"invalid escape", "path", []string{"validate-request", "POST", "/offline-secret%zz"}},
		{"invalid method", "method", []string{"validate-request", "offline-secret GET", "/bookings"}},
		{"missing header colon", "--header", append(slices.Clone(requestArgs), "--header", "Authorization offline-secret", "--body", "@offline-secret")},
		{"invalid header name", "--header", append(slices.Clone(requestArgs), "--header", "Authorization : offline-secret")},
		{"invalid header value", "--header", append(slices.Clone(requestArgs), "--header", "Authorization: offline-secret\r\nInjected: value")},
		{"JSON first", "Content-Type", append(slices.Clone(requestArgs), "--skip-security", "--header", "Content-Type: application/json", "--header", "content-type: text/plain", "--body", `{"flight":"SM101"}`)},
		{"JSON last", "Content-Type", append(slices.Clone(requestArgs), "--skip-security", "--header", "content-type: text/plain", "--header", "Content-Type: application/json", "--body", `{"flight":"SM101"}`)},
		{"invalid media parameter", "Content-Type", append(slices.Clone(requestArgs), "--skip-security", "--header", "Content-Type: application/json; offline-secret", "--body", `{"flight":"SM101"}`)},
		{"missing subtype before reading body", "Content-Type", append(slices.Clone(requestArgs), "--header", "Content-Type: offline-secret", "--body", "@offline-secret")},
		{"wildcard request media", "Content-Type", append(slices.Clone(requestArgs), "--header", "Content-Type: application/*")},
		{"invalid query syntax", "--query", append(slices.Clone(requestArgs), "--query", "offline-secret")},
		{"duplicate body", "--body", append(slices.Clone(requestArgs), "--body", "-", "--body", "offline-secret")},
		{"missing file", "--body", append(slices.Clone(requestArgs), "--body", "@offline-secret")},
		{"conflicting selectors before reading body", "--config", append(slices.Clone(requestArgs), "--config", "offline-secret", "--body", "@offline-secret")},
		{"invalid format before reading body", "--format", append(slices.Clone(requestArgs), "--format", "offline-secret", "--body", "@offline-secret")},
		{"missing response status before reading body", "--status", append(slices.Clone(response), "--body", "@offline-secret")},
		{"invalid response status before reading body", "--status", append(slices.Clone(response), "--status", "offline-secret", "--body", "@offline-secret")},
		{"out of range response status", "--status", append(slices.Clone(response), "--status", "99")},
		{"unknown response Operation", "unknown Operation", []string{"validate-response", "offline-secret", "--status", "200", "--contract", "openapi/api.yaml"}},
		{"response query is invalid", "", append(slices.Clone(response), "--status", "200", "--query", "key=offline-secret")},
		{"response skip security is invalid", "", append(slices.Clone(response), "--status", "200", "--skip-security=offline-secret")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, diag := runCLI(t, dir, 2, tc.args...)
			if out != "" || diag == "" || !strings.Contains(diag, tc.clue) || strings.Contains(diag, "offline-secret") {
				t.Fatalf("stdout=%q stderr=%q", out, diag)
			}
		})
	}
}

func checkOfflineReport(t *testing.T, out string, passed bool, anchor string, status int, kind string) {
	t.Helper()
	var report offlineReport
	decode(t, out, &report)
	if report.Passed != passed || report.OperationAnchor != anchor {
		t.Fatalf("unexpected validation result: %s", out)
	}
	if status == 0 {
		if report.Problem != nil || len(report.Violations) != 0 {
			t.Fatalf("unexpected findings: %s", out)
		}
	} else if report.Problem == nil || report.Problem.Status != status {
		t.Fatalf("expected Problem status %d: %s", status, out)
	}
	direction := "inbound"
	if status == 500 {
		direction = "outbound"
	}
	if kind != "" && !slices.ContainsFunc(report.Violations, func(finding offlineFinding) bool {
		return finding.Kind == kind && finding.Direction == direction
	}) {
		t.Fatalf("expected %s finding: %s", kind, out)
	}
}

func TestOfflineValidationRequestJSON(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "api.yaml"), "openapi: "+version+"\n"+`info: {title: Requests, version: '1'}
paths:
  /messages:
    post:
      operationId: send
      requestBody:
        required: true
        content:
          application/json: {}
          application/vnd.sample+json: {schema: {}}
          application/typed+json: {schema: {type: object, properties: {flight: {type: string}}}}
          text/plain: {}
      responses: {'204': {description: Sent}}
  /optional:
    post:
      operationId: optional
      requestBody:
        content: {application/json: {}}
      responses: {'204': {description: Sent}}
`)
		for _, tc := range []struct {
			name, media, body string
			valid             bool
		}{
			{"invalid UTF-8", "application/typed+json", "{\"flight\":\"offline-secret\xff\"}", false},
			{"malformed", "application/json", "offline-secret", false},
			{"adjacent", "application/json; charset=utf-8", "{}{}", false},
			{"whitespace", "application/vnd.sample+json", " \t\n", false},
			{"null", "application/json", "null", true},
			{"number", "application/vnd.sample+json", " 42\n", true},
			{"string", "application/json", `"ok"`, true},
			{"text", "text/plain", "offline-secret", true},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				code, status, kind := 1, 400, "body"
				if tc.valid {
					code, status, kind = 0, 0, ""
				}
				out, diag := runCLIInput(t, dir, strings.NewReader(tc.body), code, "validate-request", "POST", "/messages", "--contract", "api.yaml", "--format", "json", "--header", "Content-Type: "+tc.media, "--header", "Authorization: Bearer offline-secret", "--body", "-")
				checkOfflineReport(t, out, tc.valid, "send", status, kind)
				if diag != "" || strings.Contains(out, "offline-secret") {
					t.Fatal(out, diag)
				}
			})
		}
		out, _ := runCLI(t, dir, 0, "validate-request", "POST", "/optional", "--contract", "api.yaml", "--format", "json", "--header", "Content-Type: application/json")
		checkOfflineReport(t, out, true, "optional", 0, "")
	}
}

func TestOfflineValidationRequestMethod(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	out, _ := runCLI(t, dir, 0, "validate-request", "GET", "/status", "--format", "json")
	checkOfflineReport(t, out, true, "getStatus", 0, "")
	out, _ = runCLI(t, dir, 1, "validate-request", "get", "/status", "--format", "json")
	checkOfflineReport(t, out, false, "", 405, "")
	if !strings.Contains(out, "/method-not-allowed") {
		t.Fatal(out)
	}
}

func TestOfflineValidationOverrideWarnings(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	cfg := filepath.Join(dir, ".specmoor", "service.yaml")
	write(t, cfg, read(t, cfg)+"  missing: {validationMode: warning}\n")
	for _, tc := range []struct {
		name         string
		args         []string
		code, status int
	}{
		{"request pass", []string{"validate-request", "GET", "/status"}, 0, 0},
		{"request fail", []string{"validate-request", "GET", "/status", "--query", "detail=invalid"}, 1, 400},
		{"response pass", []string{"validate-response", "get /status", "--status", "200", "--header", "Content-Type: application/json", "--body", `"ready"`}, 0, 0},
		{"response fail", []string{"validate-response", "getStatus", "--status", "404"}, 1, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(tc.args, "--format", "json")
			out, diag := runCLI(t, dir, tc.code, args...)
			checkOfflineReport(t, out, tc.code == 0, "getStatus", tc.status, "")
			if strings.TrimSpace(diag) != `unresolved Operation override "missing"` || strings.Contains(out, "missing") || strings.Contains(strings.ToLower(out), `"warnings"`) {
				t.Errorf("stdout=%s stderr=%s", out, diag)
			}
			standalone, diag := runCLI(t, dir, tc.code, append(args, "--contract", "openapi/api.yaml")...)
			if diag != "" || standalone != out {
				t.Fatal(standalone, diag)
			}
		})
	}
}
