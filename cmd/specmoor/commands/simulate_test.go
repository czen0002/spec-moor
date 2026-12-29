package commands_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type simulatedResponse struct {
	OperationAnchor, RuleID, EnabledRuleID, Source             string
	InboundMode, OutboundMode, InboundOutcome, OutboundOutcome string
	Status                                                     int
	Headers                                                    http.Header
	Body                                                       json.RawMessage
	Violations                                                 []json.RawMessage
}

func TestOfflineSimulation(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	rulePath := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
	defs := strings.Replace(read(t, rulePath), "enabled: true", "enabled: false", 1)
	defs = strings.Replace(defs, "    response:", `    match:
      body:
        - path: $.flight
          exact: SM101
    response:`, 1) + `  - id: vip-booking
    enabled: true
    operationId: createBooking
    priority: 100
    match:
      headers: {X-Tier: {exact: VIP}}
    response:
      status: 200
      body: {status: waitlisted}
`
	write(t, rulePath, defs)
	files := map[string]string{}
	for _, name := range []string{".specmoor/service.yaml", ".specmoor/fixtures/booking-confirmed.json", ".specmoor/rules/bookings.yaml", "openapi/api.yaml", "openapi/schemas.json"} {
		files[name] = read(t, filepath.Join(dir, name))
	}
	server := startCLI(t, dir, "--port", "0")
	address := server.event(t, "listener-ready").Address
	before, _ := request(t, "POST", address, "/bookings?api_key=demo", `{"flight":"SM101"}`, 200)
	// The HTTP writer persists history after sending the response.
	waitForHistory(t, dir, 1)
	history, _ := runCLI(t, dir, 0, "logs", "--format", "json")
	var preview simulatedResponse
	for _, tc := range []struct {
		name, flight, rule, source string
		enable, vip                bool
	}{
		{"higher priority", "SM101", "vip-booking", "rule", true, true},
		{"temporary activation", "SM101", "booking-confirmed", "rule", true, false},
		{"predicate mismatch", "OTHER", "", "generated", true, false},
		{"original activation", "SM101", "", "generated", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"simulate", "POST", "/bookings", "--query", "api_key=demo", "--header", "Content-Type: application/json", "--body", `{"flight":"` + tc.flight + `"}`, "--format", "json"}
			if tc.enable {
				args = append(args, "--enable-rule", "booking-confirmed")
			}
			if tc.vip {
				args = append(args, "--header", "X-Tier: VIP")
			}
			out, _ := runCLI(t, dir, 0, args...)
			var got simulatedResponse
			decode(t, out, &got)
			if got.RuleID != tc.rule || got.Source != tc.source || got.OperationAnchor != "createBooking" || got.Status != 200 || (got.EnabledRuleID == "booking-confirmed") != tc.enable {
				t.Fatal(out)
			}
			if !tc.enable {
				assertSameJSON(t, []byte(before), got.Body)
			}
			if tc.rule == "booking-confirmed" {
				preview = got
			}
			if strings.Contains(out, "SM101") || strings.Contains(out, "api_key") || strings.Contains(out, "demo") {
				t.Fatalf("request metadata in response: %s", out)
			}
		})
	}
	afterHistory, _ := runCLI(t, dir, 0, "logs", "--format", "json")
	if history != afterHistory {
		t.Fatal("preview changed history")
	}
	for name, want := range files {
		if read(t, filepath.Join(dir, name)) != want {
			t.Fatalf("preview changed %s", name)
		}
	}
	after, _ := request(t, "POST", address, "/bookings?api_key=demo", `{"flight":"SM101"}`, 200)
	if after != before {
		t.Fatal("preview changed the running Service")
	}
	write(t, rulePath, strings.Replace(defs, "enabled: false", "enabled: true", 1))
	server.event(t, "reload-accepted")
	activated, _ := request(t, "POST", address, "/bookings?api_key=demo", `{"flight":"SM101"}`, 200)
	assertSameJSON(t, preview.Body, []byte(activated))
	write(t, rulePath, strings.Replace(defs, "operationId: createBooking", "operationId: missing", 2))
	server.event(t, "reload-rejected")
	out, _ := runCLI(t, dir, 1, "simulate", "GET", "/status", "--format", "json")
	if !strings.Contains(out, `"conflictCount":1`) || strings.Contains(out, `"status":200`) {
		t.Fatal(out)
	}
	live, _ := request(t, "POST", address, "/bookings?api_key=demo", `{"flight":"SM101"}`, 200)
	if live != activated {
		t.Fatal("running Service lost accepted Snapshot after conflict")
	}
	server.stop(t)
}

func assertSameJSON(t *testing.T, want, got []byte) {
	t.Helper()
	var a, b any
	if json.Unmarshal(want, &a) != nil || json.Unmarshal(got, &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("JSON responses differ: %s vs %s", want, got)
	}
}

type simulationCase struct {
	name, method, path, body  string
	headers                   http.Header
	query                     url.Values
	status                    int
	source, inbound, outbound string
}

func compareLiveSimulation(t *testing.T, dir, address string, tc simulationCase) simulatedResponse {
	t.Helper()
	target := "http://" + address + tc.path
	args := []string{"simulate", tc.method, tc.path, "--format", "json"}
	if len(tc.query) > 0 {
		target += "?" + tc.query.Encode()
	}
	for key, values := range tc.query {
		for _, value := range values {
			args = append(args, "--query", key+"="+value)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), tc.method, target, strings.NewReader(tc.body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = tc.headers.Clone()
	for key, values := range tc.headers {
		for _, value := range values {
			args = append(args, "--header", key+": "+value)
		}
	}
	if tc.body != "" {
		args = append(args, "--body", tc.body)
	}
	live, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Body.Close()
	body, err := io.ReadAll(live.Body)
	if err != nil {
		t.Fatal(err)
	}
	out, diag := runCLI(t, dir, 0, args...)
	var got simulatedResponse
	decode(t, out, &got)
	if got.Status != tc.status || got.Status != live.StatusCode || got.Source != tc.source || got.InboundOutcome != tc.inbound || got.OutboundOutcome != tc.outbound {
		t.Fatalf("live %d simulation %s", live.StatusCode, out)
	}
	for _, key := range []string{"Content-Type", "Allow", "Preference-Applied", "X-SpecMoor-Error"} {
		if live.Header.Get(key) != got.Headers.Get(key) {
			t.Fatalf("%s: live %v simulated %v", key, live.Header, got.Headers)
		}
	}
	if tc.source == "rule" && got.RuleID == "repeated" {
		if live.Header.Get("Set-Cookie") != "private-cookie" || live.Header.Get("X-Custom-Key") != "private-key" {
			t.Fatalf("expected credential headers on the wire")
		}
	}
	if len(body) == 0 {
		if !bytes.Equal(got.Body, []byte("null")) {
			t.Fatal(out)
		}
	} else {
		assertSameJSON(t, body, got.Body)
	}
	if strings.Contains(out+diag, "private-") {
		t.Fatal("response report leaked a credential or request value")
	}
	return got
}

func waitForHistory(t *testing.T, dir string, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, _ := runCLI(t, dir, 0, "logs", "--format", "json")
		var log struct{ Entries []json.RawMessage }
		decode(t, out, &log)
		if len(log.Entries) == count {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %d history entries, got %d", count, len(log.Entries))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOfflineSimulationHTTPParity(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	cfg := filepath.Join(dir, ".specmoor", "service.yaml")
	settings := strings.NewReplacer("mode: warning", "mode: strict", "ignoreExamples: true", "ignoreExamples: false").Replace(read(t, cfg))
	write(t, cfg, settings)
	api := filepath.Join(dir, "openapi", "api.yaml")
	extra := `        '500':
          description: Modeled error
          content:
            application/json:
              schema: {type: string}
              examples:
                first: {value: first}
                second: {value: preferred}
  /items/{id}:
    get:
      operationId: item
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        '200':
          description: Item
          content:
            application/json: {schema: {type: string}}
components:
`
	write(t, api, strings.Replace(read(t, api), "components:\n", extra, 1)+`    customKey:
      type: apiKey
      in: header
      name: X-Custom-Key
`)
	rulePath := filepath.Join(dir, ".specmoor", "rules", "items.yaml")
	write(t, rulePath, `version: 1
rules:
  - id: repeated
    enabled: true
    operationId: item
    validationMode: warning
    match:
      path: {id: {exact: a/b}}
      headers: {X-Choice: {exact: second}}
      query: {choice: {exact: second}}
    response:
      status: 200
      headers: {Set-Cookie: private-cookie, X-Custom-Key: private-key}
      template: '123'
`)
	server := startCLI(t, dir, "--port", "0")
	address := server.event(t, "listener-ready").Address
	msg := `{"flight":"private-flight"}`
	content := http.Header{"Content-Type": {"application/json"}}
	accept := content.Clone()
	accept.Set("Accept", "image/png")
	runCLI(t, dir, 0, "validate-request", "POST", "/bookings", "--body", msg, "--header", "Content-Type: application/json", "--query", "api_key=private-query", "--header", "Accept: image/png")
	for _, tc := range []simulationCase{
		{"credential presence", "POST", "/bookings", msg, content, nil, 401, "error", "failed", "bypassed"},
		{"case-sensitive method", "get", "/status", "", nil, nil, 405, "error", "bypassed", "bypassed"},
		{"method not allowed", "PUT", "/bookings", "", nil, nil, 405, "error", "bypassed", "bypassed"},
		{"HEAD suppresses Problem body", "HEAD", "/bookings", "", nil, nil, 405, "error", "bypassed", "bypassed"},
		{"negotiation", "POST", "/bookings", msg, accept, url.Values{"api_key": {"private-query"}}, 406, "error", "failed", "bypassed"},
		{"prefer modeled error and named example", "GET", "/status", "", http.Header{"Prefer": {"code=500", "example=second"}}, nil, 500, "example", "passed", "passed"},
		{"repeated fields escaped slash outbound override", "GET", "/items/a%2Fb", "", http.Header{"X-Choice": {"first", "second"}}, url.Values{"choice": {"first", "second"}}, 200, "rule", "passed", "warned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := compareLiveSimulation(t, dir, address, tc)
			switch tc.name {
			case "prefer modeled error and named example":
				if string(got.Body) != `"preferred"` || got.Headers.Get("Preference-Applied") != "code=500, example=second" {
					t.Fatal(got)
				}
			case "repeated fields escaped slash outbound override":
				if got.RuleID != "repeated" || got.InboundMode != "strict" || got.OutboundMode != "warning" || len(got.Violations) == 0 ||
					got.Headers.Get("Set-Cookie") != "[REDACTED]" || got.Headers.Get("X-Custom-Key") != "[REDACTED]" {
					t.Fatal(got)
				}
			}
		})
	}
	write(t, api, strings.Replace(read(t, api), "example: example", "example: 123", 1))
	server.event(t, "reload-accepted")
	compareLiveSimulation(t, dir, address, simulationCase{"invalid example uses runtime policy", "GET", "/status", "", nil, nil, 500, "error", "passed", "failed"})
	write(t, cfg, strings.Replace(settings, "mode: strict", "mode: strict\n  security: off", 1))
	server.event(t, "reload-accepted")
	compareLiveSimulation(t, dir, address, simulationCase{"security off", "POST", "/bookings", msg, content, nil, 200, "rule", "passed", "passed"})
	write(t, cfg, strings.Replace(settings, "validationMode: strict", "validationMode: disabled", 1))
	server.event(t, "reload-accepted")
	compareLiveSimulation(t, dir, address, simulationCase{"disabled inbound", "POST", "/bookings", `{"flight":123}`, content, nil, 200, "rule", "bypassed", "passed"})
	server.stop(t)
}

func TestOfflineSimulationArguments(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	base := []string{"simulate", "GET", "/status"}
	for _, flags := range [][]string{
		{"--enable-rule", "missing"}, {"--enable-rule", "booking-confirmed"}, {"--enable-rule", ""}, {"--enable-rule", "draft", "--enable-rule", "draft"}, {"--enable-rule", "draft", "--contract", "openapi/api.yaml"},
		{"--contract", "openapi/api.yaml", "--config", ".specmoor"}, {"--skip-security"}, {"--status", "201"},
	} {
		out, diag := runCLI(t, dir, 2, append(base, flags...)...)
		if out != "" || diag == "" {
			t.Fatalf("unexpected output for %v", flags)
		}
	}
	path := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
	write(t, path, strings.NewReplacer("enabled: true", "enabled: false", "booking-confirmed.json", "missing.json").Replace(read(t, path)))
	out, diag := runCLI(t, dir, 0, base...)
	if !strings.Contains(out+diag, "missing") {
		t.Fatalf("missing Fixture advisory: %s %s", out, diag)
	}
	runCLI(t, dir, 2, append(base, "--enable-rule", "booking-confirmed")...)
}

func TestOfflineSimulationBodyInputs(t *testing.T) {
	dir := copyFlightContract(t)
	base := []string{"simulate", "POST", "/bookings", "--contract", "openapi/api.yaml", "--header", "Content-Type: application/json", "--query", "api_key=private-query", "--format", "json", "--body"}
	body := `{"flight":"private-flight"}`
	write(t, filepath.Join(dir, "request.json"), body)
	for _, source := range []string{body, "@request.json", "-"} {
		out, diag := runCLIInput(t, dir, strings.NewReader(body), 0, append(base, source)...)
		var got simulatedResponse
		decode(t, out, &got)
		if got.Status != 200 || got.Source != "generated" || strings.Contains(out+diag, "private-") {
			t.Fatalf("unexpected result for %q: %s %s", source, out, diag)
		}
	}
	oversized := strings.Repeat("private-body", (10<<20)/12+1)
	out, diag := runCLIInput(t, dir, strings.NewReader(oversized), 2, append(base, "-")...)
	if out != "" || !strings.Contains(diag, "10 MiB") || strings.Contains(diag, "private-") {
		t.Fatalf("unexpected oversize diagnostic: %s", diag)
	}
	out, diag = runCLI(t, dir, 2, append(base, "@missing-file", "--enable-rule", "draft")...)
	if out != "" || !strings.Contains(diag, "--enable-rule") {
		t.Fatal("standalone override must be rejected before reading body input")
	}
}

func TestOfflineSimulationProxyCredentials(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	path := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
	write(t, path, strings.Replace(read(t, path), "      status: 200", "      status: 200\n      headers: {Proxy-Authorization: SENTINEL}", 1))
	server := startCLI(t, dir, "--port", "0", "--watch=false")
	address := server.event(t, "listener-ready").Address
	body := `{"flight":"SM101"}`
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+address+"/bookings?api_key=demo", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Proxy-Authorization") != "SENTINEL" {
		t.Fatal("expected proxy credential in live Rule response")
	}
	server.stop(t)

	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			out, diag := runCLI(t, dir, 0, "simulate", "POST", "/bookings", "--query", "api_key=demo", "--header", "Content-Type: application/json", "--body", body, "--format", format)
			if strings.Contains(out+diag, "SENTINEL") {
				t.Fatal("simulation exposed the proxy credential")
			}
			if format == "json" {
				var got simulatedResponse
				decode(t, out, &got)
				if got.Headers.Get("Proxy-Authorization") != "[REDACTED]" {
					t.Fatal("missing masked proxy credential")
				}
			} else if !strings.Contains(out, "Proxy-Authorization: [REDACTED]") {
				t.Fatal("missing masked proxy credential")
			}
		})
	}
}

func TestOfflineSimulationValidationOutcomes(t *testing.T) {
	dir := copyFlightContract(t)
	write(t, filepath.Join(dir, ".specmoor", "service.yaml"), `version: 1
contract: ../openapi/api.yaml
validation: {mode: strict}
operations:
  invalidExample: {validationMode: warning}
`)
	write(t, filepath.Join(dir, "openapi", "api.yaml"), `openapi: 3.1.0
info: {title: Simulation, version: '1'}
paths:
  /example:
    get:
      operationId: invalidExample
      parameters:
        - {name: detail, in: query, required: true, schema: {type: integer}}
      responses:
        '200':
          description: Unusable example schema
          content:
            application/json: {schema: {type: string, pattern: 'private-['}, example: private-example-value}
  /synthesis:
    get:
      operationId: invalidHeader
      responses:
        '200':
          description: Unusable header schema
          headers:
            Content-Length: {schema: {type: string, pattern: 'private-['}}
          content:
            application/json: {schema: {type: string}}
  /modeled:
    get:
      operationId: modeled
      responses:
        '500':
          description: Modeled failure
          content:
            application/json: {schema: {type: string}, example: unavailable}
`)
	server := startCLI(t, dir, "--port", "0", "--watch=false")
	address := server.event(t, "listener-ready").Address
	for _, tc := range []struct{ path, mode, inbound, outbound string }{
		{"/example", "warning", "warned", "failed"},
		{"/synthesis", "strict", "passed", "failed"},
		{"/modeled", "strict", "passed", "passed"},
	} {
		body, mediaType := request(t, "GET", address, tc.path, "", 500)
		if tc.outbound == "failed" {
			if mediaType != "application/problem+json" || !strings.Contains(body, "response-generation-failed") || strings.Contains(body, "private-") {
				t.Fatalf("unexpected HTTP response on %s: %s", tc.path, body)
			}
		} else if strings.TrimSpace(body) != `"unavailable"` {
			t.Fatalf("expected modeled HTTP 500 body, got %s", body)
		}
		for _, format := range []string{"json", "text"} {
			t.Run(strings.TrimPrefix(tc.path, "/")+"/"+format, func(t *testing.T) {
				out, diag := runCLI(t, dir, 0, "simulate", "GET", tc.path, "--format", format)
				if diag != "" || strings.Contains(out, "private-") || strings.Contains(out, "error parsing regexp") {
					t.Fatalf("unexpected simulation diagnostic: %s %s", out, diag)
				}
				if format == "json" {
					var got simulatedResponse
					decode(t, out, &got)
					assertSameJSON(t, got.Body, []byte(body))
					if got.Status != 500 || got.InboundMode != tc.mode || got.InboundOutcome != tc.inbound || got.OutboundMode != tc.mode || got.OutboundOutcome != tc.outbound {
						t.Fatalf("expected inbound %s and outbound %s: %s", tc.inbound, tc.outbound, out)
					}
				} else if !strings.Contains(out, "HTTP 500") || !strings.Contains(out, "Inbound: "+tc.mode+" "+tc.inbound) || !strings.Contains(out, "Outbound: "+tc.mode+" "+tc.outbound) {
					t.Fatalf("expected inbound %s and outbound %s: %s", tc.inbound, tc.outbound, out)
				}
			})
		}
	}
	server.stop(t)
}

func TestOfflineSimulationInformationalResponseValidation(t *testing.T) {
	dir := copyFlightContract(t)
	write(t, filepath.Join(dir, "openapi", "api.yaml"), `openapi: 3.1.0
info: {title: Informational responses, version: '1'}
paths:
  /hints:
    get:
      operationId: hints
      responses:
        '103': {description: Early Hints}
`)
	write(t, filepath.Join(dir, ".specmoor", "service.yaml"), `version: 1
contract: ../openapi/api.yaml
validation: {mode: strict}
`)
	write(t, filepath.Join(dir, ".specmoor", "rules", "hints.yaml"), `version: 1
rules:
  - id: early-hints
    enabled: true
    operationId: hints
    validationMode: strict
    response: {status: 103}
`)
	out, _ := runCLI(t, dir, 0, "validate-response", "hints", "--status", "103", "--format", "json")
	checkOfflineReport(t, out, true, "hints", 0, "")

	out, _ = runCLI(t, dir, 0, "simulate", "GET", "/hints", "--format", "json")
	var got simulatedResponse
	decode(t, out, &got)
	var problem struct{ Type string }
	decode(t, string(got.Body), &problem)
	if got.Status != 500 || got.RuleID != "early-hints" || got.Source != "error" ||
		problem.Type != "https://specmoor.dev/problems/response-generation-failed" {
		t.Fatalf("expected response preparation to return a generation Problem: %s", out)
	}
	if got.OutboundMode != "strict" || got.OutboundOutcome != "passed" || len(got.Violations) != 0 {
		t.Fatalf("expected successful outbound validation of the Rule response: %s", out)
	}
}

func TestOfflineSimulationRequestJSON(t *testing.T) {
	for _, tc := range []struct {
		mode, source, inbound, outbound string
		status                          int
	}{
		{"strict", "error", "failed", "bypassed", 400},
		{"warning", "rule", "warned", "passed", 200},
		{"disabled", "rule", "bypassed", "passed", 200},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := copyFlightContract(t)
			installFlightRules(t, dir)
			cfg := filepath.Join(dir, ".specmoor", "service.yaml")
			write(t, cfg, strings.Replace(read(t, cfg), "validationMode: strict", "validationMode: "+tc.mode, 1))
			api := filepath.Join(dir, "openapi", "api.yaml")
			write(t, api, strings.Replace(read(t, api), "application/json:\n            schema:\n              $ref: './schemas.json#/BookingRequest'", "application/json: {}", 1))
			server := startCLI(t, dir, "--port", "0", "--watch=false")
			address := server.event(t, "listener-ready").Address
			got := compareLiveSimulation(t, dir, address, simulationCase{tc.mode, "POST", "/bookings", "private-body", http.Header{"Content-Type": {"application/json"}}, url.Values{"api_key": {"private-query"}}, tc.status, tc.source, tc.inbound, tc.outbound})
			if got.InboundMode != tc.mode || (len(got.Violations) == 0) != (tc.mode == "disabled") {
				t.Fatal(got)
			}
		})
	}
}
