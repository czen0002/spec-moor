package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/application"
)

func TestStartServesFromBoundAddress(t *testing.T) {
	contract := strings.Replace(fallbackContract, "              examples:", "              example: example\n              examples:", 1)
	root := writeRuleService(t, startSettings, contract, `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    match: {query: {configured: {exists: true}}}
    response: {status: 200, headers: {Content-Type: application/json}, body: rule}
`)
	address := startService(t, root, nil)
	for _, tc := range []struct{ path, body string }{
		{"/sample", `"example"`},
		{"/sample?configured", `"rule"`},
	} {
		resp, body := exchange(t, address, http.MethodGet, tc.path, nil, nil)
		if resp.StatusCode != http.StatusOK || body != tc.body {
			t.Errorf("GET %s = %d %s, want 200 %s", tc.path, resp.StatusCode, body, tc.body)
		}
	}
}

func TestStartReportsAdvisoryDiagnostics(t *testing.T) {
	root := writeRuleService(t, startSettings+"operations: {missing: {validationMode: warning}}\n", fallbackContract, `version: 1
rules:
  - id: first
    enabled: true
    operationId: sample
    validationMode: warning
    match: {headers: {Authorization: {exact: private-credential}}}
    response: {status: 200, headers: {Content-Type: application/json}, body: private-payload}
  - id: second
    enabled: true
    operationId: sample
    match: {headers: {Authorization: {exact: private-credential}}}
    response: {status: 200, headers: {Content-Type: application/json}, body: rule}
`)
	events := make(chan application.Event, 1)
	startService(t, root, func(event application.Event) {
		if event.Type == "startup-diagnostics" {
			events <- event
		}
	})
	select {
	case event := <-events:
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"unresolved Operation override", "identical matchers", `"severity":"advisory"`} {
			if !strings.Contains(string(encoded), want) {
				t.Errorf("startup diagnostic omitted %q: %s", want, encoded)
			}
		}
		if strings.Contains(string(encoded), "private-") {
			t.Error("startup diagnostics exposed a credential or payload")
		}
	default:
		t.Fatal("Start did not publish advisory diagnostics before readiness")
	}
}

func TestStartRejectsConflictingCandidateBeforeBinding(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	settings := strings.Replace(startSettings, "port: 0", "port: "+port, 1)
	root := writeRuleService(t, settings, fallbackContract, `version: 1
rules:
  - id: conflicting
    enabled: true
    operationId: sample
    response: {status: 200, headers: {Content-Type: application/json}, body: false}
`)
	err = application.Start(t.Context(), application.StartOptions{StartDir: root}, func(event application.Event) {
		if event.Type == "listener-ready" {
			t.Error("conflicting candidate published readiness")
		}
	})
	var conflict *application.ReconciliationConflictError
	if !errors.As(err, &conflict) || conflict.Result.ConflictCount != 1 {
		t.Fatalf("Start error = %v, want one Reconciliation conflict before bind", err)
	}
}

func TestStartRoutesOptionsThroughContract(t *testing.T) {
	root := writeRuleService(t, startSettings, fallbackContract, "version: 1\nrules: []\n")
	address := startService(t, root, nil)
	resp, body := exchange(t, address, http.MethodOptions, "/sample", nil, nil)
	checkProblem(t, resp, body, http.StatusMethodNotAllowed, "method-not-allowed")
	if got := resp.Header.Get("Allow"); got != http.MethodGet {
		t.Errorf("OPTIONS /sample Allow = %q, want GET", got)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, "http://"+address, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Path = "*"
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	checkProblem(t, resp, string(raw), http.StatusNotFound, "operation-not-found")
}

func TestStartRoutesBeforeReadingAndReusesBufferedBody(t *testing.T) {
	for _, mode := range []string{"strict", "warning", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			root := writeRuleService(t, startSettings+"validation: {mode: "+mode+"}\n", ruleContract, `version: 1
rules:
  - id: echo
    enabled: true
    operationId: createMember
    validationMode: disabled
    match: {body: [{path: '$.name', exact: Ada}]}
    response:
      status: 200
      template: '{{toJson .Request.Body}}'
`)
			address := startService(t, root, nil)
			headers := http.Header{"Content-Type": {"application/json"}}
			const limit = 10 << 20
			oversized := strings.Repeat("x", limit+1)
			for _, tc := range []struct {
				method, path, slug, allow string
				status                    int
			}{
				{"POST", "/missing", "operation-not-found", "", 404},
				{"GET", "/members", "method-not-allowed", "POST", 405},
				{"POST", "/members", "payload-too-large", "", 413},
			} {
				resp, body := exchange(t, address, tc.method, tc.path, headers, strings.NewReader(oversized))
				checkProblem(t, resp, body, tc.status, tc.slug)
				if got := resp.Header.Get("Allow"); got != tc.allow {
					t.Errorf("%s %s Allow = %q, want %q", tc.method, tc.path, got, tc.allow)
				}
			}

			const input = `{"name":"Ada"}`
			atLimit := input + strings.Repeat(" ", limit-len(input))
			resp, body := exchange(t, address, "POST", "/members", headers, strings.NewReader(atLimit))
			if resp.StatusCode != 200 || body != input {
				t.Errorf("body at limit = %d %s, want 200 %s", resp.StatusCode, body, input)
			}
			if mode == "strict" {
				resp, body = exchange(t, address, "POST", "/members", headers, strings.NewReader(`{"name":false}`))
				checkProblem(t, resp, body, 400, "request-contract-violation")
			}
		})
	}
}

func TestStartAcknowledgesOnlyHonoredPreferences(t *testing.T) {
	contract := strings.Replace(fallbackContract, "              examples:", `              example: rule
              examples:
                other: {value: rule}
                café: {value: example}
                'a,b;c"d\e': {value: example}`, 1)
	root := writeRuleService(t, startSettings, contract, `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    match: {query: {configured: {exists: true}}}
    response:
      status: 200
      headers: {Content-Type: application/json, Preference-Applied: code=418}
      body: rule
`)
	address := startService(t, root, nil)
	for _, tc := range []struct {
		path, prefer, applied, body string
		status                      int
	}{
		{"/sample", `ignored="a,b", code="200", EXAMPLE=sample`, "code=200, example=sample", `"example"`, 200},
		{"/sample", `example=sample; example*=utf-8''other`, "example=sample", `"example"`, 200},
		{"/sample", `example="café"`, `example="café"`, `"example"`, 200},
		{"/sample", `example="a,b;c\"d\\e"; extension="a,b;c", code=200`, `code=200, example="a,b;c\"d\\e"`, `"example"`, 200},
		{"/sample", `example="sample"junk, example*=sample, example=sam/ple, code=200`, "code=200", `"rule"`, 200},
		{"/sample", "code=204, example=sample", "code=204", "", 204},
		{"/sample", "code=299, example=invalid", "", `"rule"`, 200},
		{"/sample?configured", "code=204, example=sample", "", `"rule"`, 200},
	} {
		resp, body := exchange(t, address, "GET", tc.path, http.Header{"Prefer": {tc.prefer}}, nil)
		if applied := resp.Header.Get("Preference-Applied"); resp.StatusCode != tc.status || body != tc.body || applied != tc.applied {
			t.Errorf("Prefer %q on %s: response = %d %q, Preference-Applied = %q", tc.prefer, tc.path, resp.StatusCode, body, applied)
		}
		if tc.status == 204 && resp.Header.Get("Content-Type") != "" {
			t.Errorf("bodyless response sent Content-Type %q", resp.Header.Get("Content-Type"))
		}
	}
}

func TestStartValidatesFallbackPreferenceAcknowledgements(t *testing.T) {
	for _, tc := range []struct {
		name, prefer, constraint, applied, body, problem string
		status                                           int
		required, ignoreExamples                         bool
	}{
		{name: "ordinary example rejects invalid acknowledgement", prefer: "code=200", constraint: "code=201",
			status: 500, problem: "response-contract-violation"},
		{name: "ordinary example accepts required acknowledgement", prefer: "code=200", constraint: "code=200",
			status: 200, required: true, applied: "code=200", body: `"rule"`},
		{name: "named example accepts required acknowledgement", prefer: `code=200, example="café"`, constraint: `code=200, example="café"`,
			status: 200, required: true, applied: `code=200, example="café"`, body: `"example"`},
		{name: "ordinary example drops unhonored named acknowledgement", prefer: "code=200, example=sample", constraint: "code=200",
			status: 200, required: true, applied: "code=200", body: `"rule"`},
		{name: "generated body accepts required acknowledgement", prefer: "code=200", constraint: "code=200",
			status: 200, required: true, ignoreExamples: true, applied: "code=200", body: `"generated"`},
		{name: "bodyless fallback accepts required acknowledgement", prefer: "code=204", constraint: "code=204",
			status: 204, required: true, applied: "code=204"},
		{name: "bodyless fallback rejects invalid acknowledgement", prefer: "code=204", constraint: "code=200",
			status: 500, problem: "response-generation-failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := "          headers:\n            Preference-Applied:\n              schema: {type: string, const: '" + tc.constraint + "'}\n"
			if tc.required {
				header += "              required: true\n"
			}
			settings, c := startSettings, fallbackContract
			if tc.prefer == "code=204" {
				c = strings.Replace(c, "        '204': {description: Empty}\n", "        '204':\n          description: Empty\n"+header, 1)
			} else {
				c = strings.Replace(c, "          description: Sample\n", "          description: Sample\n"+header, 1)
			}
			c = strings.Replace(c, "              examples:", `              example: rule
              examples:
                café: {value: example}`, 1)
			if tc.ignoreExamples {
				settings += "generation: {ignoreExamples: true}\n"
				c = strings.Replace(c, "enum: [generated, example, rule]", "enum: [generated]", 1)
			}
			root := writeRuleService(t, settings, c, "version: 1\nrules: []\n")
			resp, body := exchange(t, startService(t, root, nil), http.MethodGet, "/sample", http.Header{"Prefer": {tc.prefer}}, nil)
			if got := resp.Header.Get("Preference-Applied"); resp.StatusCode != tc.status || got != tc.applied {
				t.Fatalf("response = %d %q with Preference-Applied %q, want %d and %q", resp.StatusCode, body, got, tc.status, tc.applied)
			}
			if tc.problem != "" {
				checkProblem(t, resp, body, tc.status, tc.problem)
			} else if body != tc.body {
				t.Fatalf("body = %q, want %q", body, tc.body)
			}
		})
	}
}

func TestStartSelectsFinalFallbackStatuses(t *testing.T) {
	const c = `openapi: 3.1.0
info: {title: Informational responses, version: '1'}
paths:
  /success:
    get:
      operationId: sample
      responses:
        '103': {description: Early Hints}
        '200': {description: OK}
  /failure:
    get:
      responses:
        '103': {description: Early Hints}
        '404': {description: Not Found}
  /only-hints:
    get:
      responses:
        '103': {description: Early Hints}
`
	root := writeRuleService(t, startSettings, c, `version: 1
rules:
  - id: explicit-hints
    enabled: true
    operationId: sample
    match: {query: {hints: {exists: true}}}
    response: {status: 103}
`)
	address := startService(t, root, nil)
	for _, tc := range []struct {
		path, prefer, applied string
		status                int
	}{
		{"/success", "code=103", "", 200},
		{"/success", "code=103, code=200", "code=200", 200},
		{"/failure", "", "", 404},
		{"/only-hints", "code=103", "", 500},
		{"/success?hints", "", "", 500},
	} {
		t.Run(tc.path+" "+tc.prefer, func(t *testing.T) {
			resp, body := exchange(t, address, http.MethodGet, tc.path, http.Header{"Prefer": {tc.prefer}}, nil)
			if got := resp.Header.Get("Preference-Applied"); resp.StatusCode != tc.status || got != tc.applied {
				t.Errorf("status = %d, Preference-Applied = %q, want %d and %q", resp.StatusCode, got, tc.status, tc.applied)
			}
			if tc.status == 500 {
				checkProblem(t, resp, body, 500, "response-generation-failed")
			}
		})
	}
}

func TestStartValidatesFallbackContentLength(t *testing.T) {
	for _, tc := range []struct {
		name, prefer, body, problem string
		length                      string
		required, ignoreExamples    bool
	}{
		{name: "ordinary example", length: "6", required: true, body: `"rule"`},
		{name: "named example", length: "9", required: true, prefer: "example=sample", body: `"example"`},
		{name: "generated", length: "11", required: true, ignoreExamples: true, body: `"generated"`},
		{name: "invalid ordinary example", length: "99", problem: "response-contract-violation"},
		{name: "invalid generated", length: "99", ignoreExamples: true, problem: "response-generation-failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := "          headers:\n            Content-Length:\n              schema: {type: integer, const: " + tc.length + "}\n"
			if tc.required {
				headers += "              required: true\n"
			}
			c := strings.Replace(fallbackContract, "          description: Sample\n", "          description: Sample\n"+headers, 1)
			c = strings.Replace(c, "              examples:", "              example: rule\n              examples:", 1)
			settings := startSettings
			if tc.ignoreExamples {
				settings += "generation: {ignoreExamples: true}\n"
				c = strings.Replace(c, "enum: [generated, example, rule]", "enum: [generated]", 1)
			}
			root := writeRuleService(t, settings, c, "version: 1\nrules: []\n")
			resp, body := exchange(t, startService(t, root, nil), http.MethodGet, "/sample", http.Header{"Prefer": {tc.prefer}}, nil)
			if tc.problem != "" {
				checkProblem(t, resp, body, 500, tc.problem)
			} else if resp.StatusCode != 200 || body != tc.body || resp.Header.Get("Content-Length") != tc.length {
				t.Fatalf("response = %d %q with Content-Length %q, want 200 %q with length %s",
					resp.StatusCode, body, resp.Header.Get("Content-Length"), tc.body, tc.length)
			}
		})
	}
}

func TestStartValidatesRuleWithoutConfiguredPreferenceAcknowledgement(t *testing.T) {
	c := strings.Replace(fallbackContract, "          description: Sample\n", `          description: Sample
          headers:
            Preference-Applied:
              required: true
              schema: {type: string}
`, 1)
	const rule = `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    response:
      status: 200
      headers: {Content-Type: application/json, Preference-Applied: code=418}
      body: rule
`
	t.Run("strict Reconciliation", func(t *testing.T) {
		root := writeRuleService(t, startSettings, c, rule)
		var conflict *application.ReconciliationConflictError
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := application.Start(ctx, application.StartOptions{StartDir: root}, func(event application.Event) {
			if event.Type == "listener-ready" {
				cancel()
			}
		})
		if !errors.As(err, &conflict) || conflict.Result.ConflictCount != 1 ||
			conflict.Result.Violations[0].ParameterName != "Preference-Applied" {
			t.Fatalf("Start error = %v, want missing Preference-Applied conflict", err)
		}
	})

	t.Run("warning response", func(t *testing.T) {
		root := writeRuleService(t, startSettings+"validation: {mode: warning}\n", c, rule)
		warnings := make(chan application.Event, 1)
		address := startService(t, root, func(event application.Event) {
			if event.Type == "contract-violation" {
				warnings <- event
			}
		})
		resp, body := exchange(t, address, http.MethodGet, "/sample", http.Header{"Prefer": {"code=200"}}, nil)
		if resp.StatusCode != 200 || body != `"rule"` || resp.Header.Get("Preference-Applied") != "" {
			t.Fatalf("Rule response = %d %s %s", resp.StatusCode, resp.Header, body)
		}
		select {
		case event := <-warnings:
			if len(event.Violations) != 1 || event.Violations[0].ParameterName != "Preference-Applied" {
				t.Fatalf("outbound warning = %+v", event)
			}
		default:
			t.Fatal("outbound validation produced no warning for the missing header")
		}
	})
}

func TestStartPreservesHeadContentLength(t *testing.T) {
	const contract = `openapi: 3.1.0
info: {title: HEAD response metadata, version: '1'}
paths:
  /sample:
    head:
      operationId: sampleHead
      responses:
        '200':
          description: Representation metadata
          headers:
            Content-Length:
              required: true
              schema: {type: integer, const: 45}
        '202': {description: Accepted}
        '204': {description: No Content}
        '205': {description: Reset Content}
        '304': {description: Not Modified}
`
	root := writeRuleService(t, startSettings, contract, `version: 1
rules:
  - id: sample
    enabled: true
    operationId: sampleHead
    response: {status: 200, headers: {Content-Length: '45'}}
  - id: accepted
    enabled: true
    operationId: sampleHead
    match: {query: {status: {exact: '202'}}}
    response: {status: 202, headers: {Content-Length: invalid}}
  - id: no-content
    enabled: true
    operationId: sampleHead
    match: {query: {status: {exact: '204'}}}
    response: {status: 204, headers: {Content-Length: '45'}}
  - id: reset-content
    enabled: true
    operationId: sampleHead
    match: {query: {status: {exact: '205'}}}
    response: {status: 205, headers: {Content-Length: '45'}}
  - id: not-modified
    enabled: true
    operationId: sampleHead
    match: {query: {status: {exact: '304'}}}
    response: {status: 304, headers: {Content-Length: '45'}}
`)
	address := startService(t, root, nil)
	for _, tc := range []struct {
		query, length string
		status        int
	}{
		{"", "45", 200},
		{"?status=202", "", 202},
		{"?status=204", "", 204},
		{"?status=205", "0", 205},
		{"?status=304", "", 304},
	} {
		resp, body := exchange(t, address, http.MethodHead, "/sample"+tc.query, nil, nil)
		if resp.StatusCode != tc.status || resp.Header.Get("Content-Length") != tc.length || body != "" {
			t.Errorf("HEAD /sample%s = %d %q with Content-Length %q, want %d and %q",
				tc.query, resp.StatusCode, body, resp.Header.Get("Content-Length"), tc.status, tc.length)
		}
	}
}

func TestStartValidatesZeroContentLengthForResetContent(t *testing.T) {
	const c = `openapi: 3.1.0
info: {title: Reset Content, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '205':
          description: Reset Content
          headers:
            Content-Length:
              required: true
              schema: {type: integer, const: 0}
`
	const rule = `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    response: {status: 205, headers: {Content-Length: '0', Content-Type: text/plain}}
`
	const noRules = "version: 1\nrules: []\n"
	for _, tc := range []struct {
		name, contract, rules string
		invalid               bool
	}{
		{name: "fallback", contract: c, rules: noRules},
		{name: "Rule with zero length", contract: c, rules: rule},
		{name: "Rule with nonzero length", contract: c, rules: strings.Replace(rule, "'0'", "'45'", 1)},
		{name: "fallback violates the declared length", contract: strings.Replace(c, "const: 0", "const: 45", 1), rules: noRules, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeRuleService(t, startSettings, tc.contract, tc.rules)
			resp, body := exchange(t, startService(t, root, nil), http.MethodGet, "/sample", nil, nil)
			if tc.invalid {
				checkProblem(t, resp, body, 500, "response-generation-failed")
			} else if length, media := resp.Header.Get("Content-Length"), resp.Header.Get("Content-Type"); resp.StatusCode != 205 || body != "" || length != "0" || media != "" {
				t.Errorf("GET /sample = %d %q with Content-Length %q and Content-Type %q, want 205 with length 0 and no content",
					resp.StatusCode, body, length, media)
			}
		})
	}
}

func TestStartUsesRenderedLengthForRuleResponse(t *testing.T) {
	c := strings.Replace(fallbackContract, "          description: Sample\n", `          description: Sample
          headers:
            Content-Length:
              required: true
              schema: {type: integer, const: 6}
`, 1)
	const rule = `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    response:
      status: 200
      headers: {Content-Type: application/json, Content-Length: '2', Transfer-Encoding: chunked, Trailer: X-Rule-Trailer}
      body: rule
`
	for _, tc := range []struct{ name, rule string }{
		{"configured length", rule},
		{"computed length", strings.Replace(rule, ", Content-Length: '2'", "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeRuleService(t, startSettings, c, tc.rule)
			resp, body := exchange(t, startService(t, root, nil), http.MethodGet, "/sample", nil, nil)
			if resp.StatusCode != 200 || resp.ContentLength != 6 || body != `"rule"` || len(resp.Trailer) != 0 {
				t.Fatalf("response = %d %q with Content-Length %d and trailers %v", resp.StatusCode, body, resp.ContentLength, resp.Trailer)
			}
		})
	}
}

func TestStartDefersTemplateContentLengthUntilRendering(t *testing.T) {
	c := strings.Replace(fallbackContract, "          description: Sample\n", `          description: Sample
          headers:
            Content-Length:
              required: true
              schema: {type: integer, const: 6}
`, 1)
	const rule = `version: 1
rules:
  - id: configured
    enabled: true
    operationId: sample
    response:
      status: 200
      headers: {Content-Type: application/json, Content-Length: '2'}
      template: '{{toJson (.Request.Query "name")}}'
`
	for _, tc := range []struct{ name, rule string }{
		{"configured length", rule},
		{"computed length", strings.Replace(rule, ", Content-Length: '2'", "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeRuleService(t, startSettings, c, tc.rule)
			address := startService(t, root, nil)
			resp, body := exchange(t, address, http.MethodGet, "/sample?name=rule", nil, nil)
			if resp.StatusCode != 200 || resp.ContentLength != 6 || body != `"rule"` {
				t.Fatalf("response = %d %q with Content-Length %d", resp.StatusCode, body, resp.ContentLength)
			}
			resp, body = exchange(t, address, http.MethodGet, "/sample?name=too-long", nil, nil)
			checkProblem(t, resp, body, 500, "response-contract-violation")
		})
	}
	t.Run("missing static header", func(t *testing.T) {
		withStaticHeader := strings.Replace(c, "            Content-Length:\n", `            X-Rule-Header:
              required: true
              schema: {type: string}
            Content-Length:
`, 1)
		root := writeRuleService(t, startSettings, withStaticHeader, rule)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := application.Start(ctx, application.StartOptions{StartDir: root}, func(event application.Event) {
			if event.Type == "listener-ready" {
				cancel()
			}
		})
		var conflict *application.ReconciliationConflictError
		if !errors.As(err, &conflict) || conflict.Result.ConflictCount != 1 ||
			conflict.Result.Violations[0].ParameterName != "X-Rule-Header" {
			t.Fatalf("Start error = %v, want missing X-Rule-Header conflict", err)
		}
	})
}

func TestStartKeepsInboundAndOutboundPolicyIndependent(t *testing.T) {
	const rules = `version: 1
rules:
  - id: advisory
    enabled: true
    operationId: createMember
    validationMode: warning
    match: {query: {advisory: {exists: true}}}
    response:
      status: 200
      body: {name: 1}
  - id: strict
    enabled: true
    operationId: createMember
    validationMode: strict
    response:
      status: 200
      headers: {Content-Type: application/json}
      template: '{{toJson .Request.Body}}'
`
	for _, mode := range []string{"strict", "warning"} {
		t.Run(mode, func(t *testing.T) {
			root := writeRuleService(t, startSettings+"validation: {mode: "+mode+"}\n", ruleContract, rules)
			events := make(chan application.Event, 4)
			address := startService(t, root, func(event application.Event) {
				if event.Type == "contract-violation" {
					events <- event
				}
			})
			headers := http.Header{"Content-Type": {"application/json"}, "Accept": {"application/private-marker"}}
			if mode == "strict" {
				resp, body := exchange(t, address, "POST", "/members?advisory", headers, strings.NewReader(`{"name":"Ada"}`))
				checkProblem(t, resp, body, 406, "not-acceptable")
				if strings.Contains(body, "private-marker") {
					t.Fatal("Problem Details exposed an Accept value")
				}
				return
			}

			resp, body := exchange(t, address, "POST", "/members", headers, strings.NewReader(`{"name":"Ada"}`))
			if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" || body != `{"name":"Ada"}` {
				t.Fatalf("warning Accept with strict Rule = %d %s %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
			}
			select {
			case event := <-events:
				if event.OperationAnchor != "createMember" || len(event.Violations) != 1 ||
					event.Violations[0].Direction != "inbound" || event.Violations[0].Kind != "accept" {
					t.Fatalf("warning = %+v", event)
				}
				encoded, err := json.Marshal(event)
				if err != nil || strings.Contains(string(encoded), "private-marker") || strings.Contains(string(encoded), "Ada") {
					t.Fatalf("unsafe warning %s, error %v", encoded, err)
				}
			default:
				t.Fatal("warning Accept produced no diagnostic")
			}

			resp, body = exchange(t, address, "POST", "/members", headers, strings.NewReader(`{"name":false}`))
			checkProblem(t, resp, body, 500, "response-contract-violation")
			if got := resp.Header.Get("X-SpecMoor-Error"); got != "response-contract-violation" {
				t.Fatalf("X-SpecMoor-Error = %q", got)
			}
		})
	}
}

func TestStartPreservesGenerationFailuresAcrossModes(t *testing.T) {
	const contract = `openapi: 3.1.0
info: {title: Fallback failures, version: '1'}
paths:
  /impossible:
    get:
      responses:
        '200':
          description: Unsatisfiable response
          content:
            application/json:
              schema: {type: integer, minimum: 3, maximum: 2}
  /xml:
    get:
      responses:
        '200':
          description: Unsupported synthesis
          content:
            application/xml:
              schema: {type: object}
`
	for _, mode := range []string{"strict", "warning", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			root := writeRuleService(t, startSettings+"validation: {mode: "+mode+"}\ngeneration: {maxRetries: 1}\n", contract, "version: 1\nrules: []\n")
			address := startService(t, root, nil)
			headers := http.Header{"Prefer": {"code=200"}}
			resp, body := exchange(t, address, "GET", "/impossible", headers, nil)
			checkProblem(t, resp, body, 500, "response-generation-failed")
			if got := resp.Header.Get("Preference-Applied"); got != "" {
				t.Errorf("generation failure reported Preference-Applied %q", got)
			}
			waitForHistory(t, root, 1)
			resp, body = exchange(t, address, "GET", "/xml", nil, nil)
			checkProblem(t, resp, body, 501, "unsupported-response-media-type")
			entry := waitForHistory(t, root, 2)[0]
			if entry.InboundMode == nil || string(*entry.InboundMode) != mode || entry.OutboundMode != nil {
				t.Fatalf("unsupported synthesis evaluated outbound validation: %+v", entry)
			}
		})
	}
}

func TestStartServesOpenAPI31FallbacksDeterministicallyAcrossModes(t *testing.T) {
	const c = `openapi: 3.1.0
info: {title: Fallback responses, version: '1'}
paths:
  /dependent:
    get:
      responses:
        '200':
          description: Generated object
          content:
            application/json:
              schema:
                type: object
                required: [id]
                properties: {id: {type: integer, enum: [7]}}
                dependentSchemas: {id: {type: object, required: [title], properties: {title: {type: string, enum: [ok]}}}}
  /positional:
    get:
      responses:
        '200':
          description: Generated array
          content:
            application/json:
              schema: {type: array, minItems: 1, prefixItems: [{type: integer, minimum: 4}]}
  /impossible-dependent:
    get:
      responses:
        '200':
          description: Unsatisfiable object
          content:
            application/json:
              schema:
                type: object
                required: [id]
                properties: {id: {const: private-payload}}
                dependentSchemas: {id: {required: [title]}}
                not: {required: [title]}
  /impossible-positional:
    get:
      responses:
        '200':
          description: Unsatisfiable array
          content:
            application/json:
              schema: {type: array, minItems: 2, prefixItems: [{const: private-payload}], items: false}
`
	for _, mode := range []string{"strict", "warning", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			settings := startSettings + "validation: {mode: " + mode + "}\ngeneration: {seed: 42, ignoreExamples: true}\n"
			root := writeRuleService(t, settings, c, "version: 1\nrules: []\n")
			address := startService(t, root, nil)
			for _, path := range []string{"/dependent", "/positional"} {
				resp, body := exchange(t, address, http.MethodGet, path, nil, nil)
				if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("GET %s = %d %q", path, resp.StatusCode, body)
				}
				if path == "/dependent" {
					if body != `{"id":7,"title":"ok"}` {
						t.Fatalf("dependent response = %s", body)
					}
				} else {
					var items []int
					if err := json.Unmarshal([]byte(body), &items); err != nil || len(items) != 1 || items[0] < 4 {
						t.Fatalf("positional response = %s, want a single integer of at least 4", body)
					}
				}
				repeat, repeatedBody := exchange(t, address, http.MethodGet, path, nil, nil)
				if repeat.StatusCode != http.StatusOK || repeatedBody != body {
					t.Errorf("repeated GET %s = %d %s, want 200 %s", path, repeat.StatusCode, repeatedBody, body)
				}
			}
			for _, path := range []string{"/impossible-dependent", "/impossible-positional"} {
				headers := http.Header{"Authorization": {"Bearer private-credential"}}
				resp, body := exchange(t, address, http.MethodGet, path, headers, nil)
				checkProblem(t, resp, body, http.StatusInternalServerError, "response-generation-failed")
				if !strings.Contains(body, `"direction":"outbound"`) || strings.Contains(body, "private-") {
					t.Errorf("unsafe or missing outbound violation for %s: %s", path, body)
				}
			}
		})
	}
}

func TestStartOmitsUndeclaredResponseContentType(t *testing.T) {
	const contract = `openapi: 3.1.0
info: {title: Untyped response, version: '1'}
paths:
  /sample:
    get:
      operationId: untyped
      responses:
        '200': {description: Legacy response}
`
	root := writeRuleService(t, startSettings, contract, `version: 1
rules:
  - id: untyped
    enabled: true
    operationId: untyped
    validationMode: disabled
    response: {status: 200, body: legacy}
`)
	resp, body := exchange(t, startService(t, root, nil), "GET", "/sample", nil, nil)
	if resp.StatusCode != 200 || body != "legacy" {
		t.Fatalf("untyped response = %d %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Type"); got != "" {
		t.Fatalf("untyped response got Content-Type %q", got)
	}
}

func checkProblem(t *testing.T, response *http.Response, body string, status int, slug string) {
	t.Helper()
	var problem struct {
		Type   string
		Status int
	}
	if err := json.Unmarshal([]byte(body), &problem); err != nil {
		t.Fatalf("decode Problem Details from HTTP %d: %v, body %q", response.StatusCode, err, body)
	}
	if response.StatusCode != status || problem.Status != status || problem.Type != "https://specmoor.dev/problems/"+slug ||
		response.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("response = %d %s %s, want Problem Details %d %s", response.StatusCode, response.Header.Get("Content-Type"), body, status, slug)
	}
}

const startSettings = "version: 1\ncontract: ../contract.yaml\nserver: {port: 0}\n"

func startService(t *testing.T, root string, report func(application.Event)) string {
	t.Helper()
	return startServiceWithOptions(t, application.StartOptions{StartDir: root}, report)
}

func startServiceWithOptions(t *testing.T, options application.StartOptions, report func(application.Event)) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- application.Start(ctx, options, func(event application.Event) {
			if event.Type == "listener-ready" {
				ready <- event.Address
			}
			if report != nil {
				report(event)
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("Start: %v", err)
			}
		case <-time.After(12 * time.Second):
			t.Error("Start did not return after cancellation")
		}
	})
	select {
	case address := <-ready:
		return address
	case err := <-done:
		done <- err
		t.Fatalf("Start before listener-ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("listener-ready not published")
	}
	return ""
}

func exchange(t *testing.T, address, method, path string, headers http.Header, payload io.Reader) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+address+path, payload)
	if err != nil {
		t.Fatal(err)
	}
	if headers != nil {
		req.Header = headers
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}
