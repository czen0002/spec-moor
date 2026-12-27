package application_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/persistence"
)

func TestServiceRecordsDirectionalHistory(t *testing.T) {
	root := writeRuleService(t, startSettings+"validation: {mode: warning}\n", ruleContract, `version: 1
rules:
  - id: echo
    enabled: true
    operationId: createMember
    validationMode: disabled
    response:
      status: 200
      template: '{{toJson .Request.Body}}'
  - id: strict-echo
    enabled: true
    operationId: createMember
    priority: 1
    validationMode: strict
    match: {query: {strict: {exists: true}}}
    response:
      status: 200
      template: '{{toJson .Request.Body}}'
`)
	address := startService(t, root, nil)
	exchange(t, address, http.MethodGet, "/missing", nil, nil)
	waitForHistory(t, root, 1)
	exchange(t, address, http.MethodGet, "/members", nil, nil)
	waitForHistory(t, root, 2)
	exchange(t, address, http.MethodPost, "/members", http.Header{"Content-Type": {"application/json"}}, strings.NewReader(`{"name":false}`))

	entries := waitForHistory(t, root, 3)
	mixed := entries[0]
	if mixed.StatusCode != 200 || mixed.OperationAnchor != "createMember" || mixed.MatchedRuleID != "echo" ||
		mixed.ResponseSource != "rule" || mixed.ValidationStatus != "warned" ||
		mixed.InboundMode == nil || *mixed.InboundMode != config.Warning ||
		mixed.OutboundMode == nil || *mixed.OutboundMode != config.Disabled {
		t.Fatalf("mixed-mode entry = %+v", mixed)
	}
	if len(mixed.Violations) != 1 {
		t.Fatalf("expected an inbound violation, got %+v", mixed.Violations)
	}
	finding := mixed.Violations[0]
	if finding.Direction != "inbound" || (finding.Pointer == nil || *finding.Pointer != "/name") || finding.Reason == "" ||
		finding.SpecFile != "contract.yaml" || finding.SpecLine < 1 || finding.SpecColumn < 1 {
		t.Fatalf("violation = %+v", finding)
	}

	for _, entry := range entries[1:] {
		if entry.InboundMode != nil || entry.OutboundMode != nil || len(entry.Violations) != 0 ||
			entry.OperationAnchor != "" || entry.ValidationStatus != "bypassed" || entry.ResponseSource != "error" ||
			entry.Method != http.MethodGet || entry.Timestamp.IsZero() || entry.DurationMS < 0 {
			t.Errorf("routing-only entry = %+v", entry)
		}
	}
	if entries[1].StatusCode != 405 || entries[1].Path != "/members" ||
		entries[2].StatusCode != 404 || entries[2].Path != "/missing" {
		t.Errorf("routing entries = %+v", entries[1:])
	}
	resp, body := exchange(t, address, http.MethodPost, "/members?strict", http.Header{"Content-Type": {"application/json"}}, strings.NewReader(`{"name":false}`))
	checkProblem(t, resp, body, http.StatusInternalServerError, "response-contract-violation")
	failed := waitForHistory(t, root, 4)[0]
	if failed.InboundMode == nil || *failed.InboundMode != config.Warning ||
		failed.OutboundMode == nil || *failed.OutboundMode != config.Strict || failed.ValidationStatus != "failed" ||
		len(failed.Violations) != 2 || failed.Violations[0].Direction != "inbound" || failed.Violations[1].Direction != "outbound" {
		t.Fatalf("mixed-mode failure entry = %+v", failed)
	}

}

func TestHistoryDistinguishesWholeBodyPointerFromAbsentPointer(t *testing.T) {
	c := strings.Replace(ruleContract, "operationId: createMember", `operationId: createMember
      parameters:
        - {name: trace, in: query, required: true, schema: {type: string}}`, 1)
	root := writeRuleService(t, startSettings, c, historyRules)
	headers := http.Header{"Content-Type": {"application/json"}}
	resp, _ := exchange(t, startService(t, root, nil), http.MethodPost, "/members", headers, strings.NewReader("false"))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("HTTP status = %d, want 400", resp.StatusCode)
	}
	entry := waitForHistory(t, root, 1)[0]
	if len(entry.Violations) != 2 {
		t.Fatalf("history should retain body and parameter violations: %+v", entry.Violations)
	}
	for _, finding := range entry.Violations {
		encoded, err := json.Marshal(finding)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		if finding.ParameterName == "trace" {
			if _, present := fields["pointer"]; present {
				t.Fatalf("parameter violation has a body pointer: %s", encoded)
			}
		} else if string(fields["pointer"]) != `""` {
			t.Fatalf("whole-body violation needs the empty JSON Pointer: %s", encoded)
		}
	}
}

func TestHistoryDefaultsMaskCredentialsAndOmitEchoedBodies(t *testing.T) {
	root := writeRuleService(t, startSettings, historyContract, historyRules)
	address := startService(t, root, nil)
	const path = "/members?tag=one&query%2Fkey=private-query&tag=two&query%2fkey=private-second&query%2Fkey"
	const query = "tag=one&query%2Fkey=[REDACTED]&tag=two&query%2fkey=[REDACTED]&query%2Fkey=[REDACTED]"
	payload := `{"name":"private-auth"}`
	headers := http.Header{
		"Content-Type":   {"application/json"},
		"Authorization":  {"private-auth", "private-auth-second"},
		"Cookie":         {"private-cookie=one", "private-cookie=two"},
		"X-Api-Key":      {"private-static"},
		"X-Contract-Key": {"private-contract"},
		"X-Track":        {"one", "two"},
	}
	resp, body := exchange(t, address, http.MethodPost, path, headers, strings.NewReader(payload))
	if resp.StatusCode != http.StatusOK || body != payload || resp.Header.Get("Set-Cookie") != "private-cookie=echo" ||
		resp.Header.Get("X-Contract-Key") != "private-reply" {
		t.Fatalf("response was %d %q", resp.StatusCode, body)
	}

	entry := waitForHistory(t, root, 1)[0]
	if entry.Query != query || entry.RequestBody != nil || entry.ResponseBody != nil {
		t.Fatalf("masked query or body omission failed: %+v", entry)
	}
	for name, count := range map[string]int{"Authorization": 2, "Cookie": 2, "X-Api-Key": 1, "X-Contract-Key": 1} {
		values := entry.RequestHeaders.Values(name)
		if len(values) != count {
			t.Errorf("%s retained %d values, want %d", name, len(values), count)
		}
		for _, value := range values {
			if value != "[REDACTED]" {
				t.Errorf("%s contains an unmasked value", name)
			}
		}
	}
	if got := strings.Join(entry.RequestHeaders.Values("X-Track"), ","); got != "one,two" {
		t.Errorf("repeatable header values = %q", got)
	}
	for _, name := range []string{"Set-Cookie", "X-Contract-Key"} {
		if entry.ResponseHeaders.Get(name) != "[REDACTED]" {
			t.Errorf("%s response value was not masked", name)
		}
	}

	persisted, err := persistence.List(t.Context(), filepath.Join(root, ".specmoor", ".local", "history.db"), persistence.ListOptions{Limit: 1})
	if err != nil || len(persisted) != 1 {
		t.Fatalf("read persisted history: %v", err)
	}
	row := persisted[0]
	if row.Query != query || row.RequestHeaders.Get("Authorization") != "[REDACTED]" ||
		row.ResponseHeaders.Get("Set-Cookie") != "[REDACTED]" || row.RequestBody != nil || row.ResponseBody != nil {
		t.Fatal("the raw history row exposed a credential or body")
	}

	exchange(t, address, http.MethodGet, "/missing?query%2Fkey=private-route", headers, nil)
	routing := waitForHistory(t, root, 2)[0]
	if routing.Query != "query%2Fkey=[REDACTED]" || routing.RequestHeaders.Get("X-Contract-Key") != "[REDACTED]" {
		t.Fatal("routing-only history exposed Contract credentials")
	}
}

const historyContract = ruleContract + `
components:
  securitySchemes:
    headerKey: {type: apiKey, in: header, name: X-Contract-Key}
    queryKey: {type: apiKey, in: query, name: query/key}
    cookieKey: {type: apiKey, in: cookie, name: private-cookie}
`

const historyRules = `version: 1
rules:
  - id: echo
    enabled: true
    operationId: createMember
    validationMode: disabled
    response:
      status: 200
      headers: {Set-Cookie: private-cookie=echo, X-Contract-Key: private-reply}
      template: '{{toJson .Request.Body}}'
`

func TestHistoryCaptureAndRedactionAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name, settings, authorization string
		capture                       bool
	}{
		{"capture keeps masking", "captureBodies: true", "[REDACTED]", true},
		{"unmask keeps omission", "redactSensitive: false", "private-auth", false},
		{"capture and unmask", "captureBodies: true, redactSensitive: false", "private-auth", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := startSettings + "history: {" + tc.settings + "}\n"
			root := writeRuleService(t, settings, historyContract, historyRules)
			headers := http.Header{"Authorization": {"private-auth"}, "Content-Type": {"application/json"}}
			payload := `{"name":"private-auth ` + strings.Repeat("é", 33_000) + `"}`
			resp, body := exchange(t, startService(t, root, nil), http.MethodPost, "/members", headers, strings.NewReader(payload))
			if resp.StatusCode != 200 || body != payload {
				t.Fatal("the echo response did not preserve the payload")
			}
			entry := waitForHistory(t, root, 1)[0]
			if entry.RequestHeaders.Get("Authorization") != tc.authorization {
				t.Error("authorization masking changed with the capture policy")
			}
			for _, captured := range []*string{entry.RequestBody, entry.ResponseBody} {
				if !tc.capture {
					if captured != nil {
						t.Error("opt-out body was persisted")
					}
					continue
				}
				const suffix = "...[truncated]"
				if captured == nil || len(*captured) < (64<<10)-1 || len(*captured) > 64<<10 ||
					!utf8.ValidString(*captured) || !strings.HasSuffix(*captured, suffix) ||
					!strings.HasPrefix(payload, strings.TrimSuffix(*captured, suffix)) ||
					!strings.Contains(*captured, "private-auth") {
					t.Error("captured body needs its original bounded UTF-8 prefix and truncation marker")
				}
			}
		})
	}
}

func TestHistoryRepresentsBinaryAndInvalidUTF8Bodies(t *testing.T) {
	settings := startSettings + "validation: {mode: disabled}\nhistory: {captureBodies: true}\n"
	root := writeRuleService(t, settings, ruleContract, `version: 1
rules:
  - id: binary
    enabled: true
    operationId: createMember
    response:
      status: 200
      headers: {Content-Type: application/octet-stream}
      fixture: raw.bin
`)
	fixtures := filepath.Join(root, ".specmoor", "fixtures")
	if err := os.Mkdir(fixtures, 0o700); err != nil {
		t.Fatal(err)
	}
	const binary = "\x00\xff\xfe"
	if err := os.WriteFile(filepath.Join(fixtures, "raw.bin"), []byte(binary), 0o600); err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"Content-Type": {"text/plain"}}
	resp, body := exchange(t, startService(t, root, nil), http.MethodPost, "/members", headers, strings.NewReader(binary))
	if resp.StatusCode != 200 || body != binary {
		t.Fatal("the HTTP response did not preserve the binary payload")
	}
	entry := waitForHistory(t, root, 1)[0]
	if entry.InboundMode == nil || *entry.InboundMode != config.Disabled ||
		entry.OutboundMode == nil || *entry.OutboundMode != config.Disabled || entry.ValidationStatus != "bypassed" {
		t.Fatalf("disabled validation history = %+v", entry)
	}
	if entry.RequestBody == nil || *entry.RequestBody != "<binary body: 3 bytes, text/plain>" ||
		entry.ResponseBody == nil || *entry.ResponseBody != "<binary body: 3 bytes, application/octet-stream>" {
		t.Fatalf("body placeholders = %v and %v", entry.RequestBody, entry.ResponseBody)
	}
}

func TestHistoryRepresentsPrintableBinaryMediaAndKeepsText(t *testing.T) {
	settings := startSettings + "validation: {mode: disabled}\nhistory: {captureBodies: true}\n"
	root := writeRuleService(t, settings, ruleContract, `version: 1
rules:
  - id: binary
    enabled: true
    operationId: createMember
    response:
      status: 200
      headers: {Content-Type: application/msgpack}
      template: '*'
`)
	address := startService(t, root, nil)
	headers := http.Header{"Content-Type": {"application/msgpack"}}
	resp, body := exchange(t, address, http.MethodPost, "/members", headers, strings.NewReader("*"))
	if resp.StatusCode != http.StatusOK || body != "*" {
		t.Fatalf("HTTP response = %d %q, want MessagePack integer payload", resp.StatusCode, body)
	}
	entry := waitForHistory(t, root, 1)[0]
	for _, captured := range []*string{entry.RequestBody, entry.ResponseBody} {
		if captured == nil || *captured != "<binary body: 1 bytes, application/msgpack>" {
			t.Fatalf("binary body must use its length and type placeholder: %+v", entry)
		}
	}

	for i, tc := range []struct {
		mediaType, body, placeholder string
	}{
		{"application/cbor-seq", ")", "<binary body: 1 bytes, application/cbor-seq>"},
		{"application/vnd.service+cbor-seq; charset=utf-8", ")", "<binary body: 1 bytes, application/vnd.service+cbor-seq>"},
		{"application/vnd.service.binary", "*", "<binary body: 1 bytes, application/vnd.service.binary>"},
		{"text/plain", "%PDF-1.0\n%%EOF\n", "<binary body: 15 bytes, text/plain>"},
		{"text/plain", "BMI is 22", ""},
		{"text/plain; charset=utf-8", "text é", ""},
		{"application/x-ndjson", "{\"name\":\"Ada\"}\n{\"name\":\"Lin\"}\n", ""},
		{"application/graphql; charset=utf-8", "query { member { name } }", ""},
		{"application/sql", "SELECT 'é';", ""},
		{"application/json-seq", "\x1e{\"name\":\"Ada\"}\n", ""},
		{"application/toml", "name = \"Ada\"\n", ""},
		{"application/ecmascript", "export const name = \"Ada\";", ""},
		{"application/vnd.service.source; charset=utf-8", "name = Ada", ""},
		{"message/rfc822", "From: ada@example.test\r\nSubject: Hello\r\n\r\nHello\r\n", ""},
	} {
		headers.Set("Content-Type", tc.mediaType)
		exchange(t, address, http.MethodPost, "/members", headers, strings.NewReader(tc.body))
		captured := waitForHistory(t, root, i+2)[0].RequestBody
		want := tc.body
		if tc.placeholder != "" {
			want = tc.placeholder
		}
		if captured == nil {
			t.Errorf("%s body was omitted", tc.mediaType)
		} else if *captured != want {
			t.Errorf("%s body = %q, want %q", tc.mediaType, *captured, want)
		}
	}
}

func TestHistoryMasksCredentialsDeclaredByEarlierAndCurrentContracts(t *testing.T) {
	root := writeRuleService(t, startSettings+"history: {redactSensitive: false}\n", historyContract, historyRules)
	headers := http.Header{
		"Content-Type": {"application/json"}, "X-Contract-Key": {"former-header"},
		"X-New-Key": {"current-header"}, "X-Track": {"safe"},
	}
	exchange(t, startService(t, root, nil), http.MethodPost,
		"/members?query%2Fkey=former-query&query%2fkey=second&new%2Fkey=current-query&track=safe", headers,
		strings.NewReader(`{"name":"Ada"}`))
	raw := waitForHistory(t, root, 1)[0]
	if raw.RequestHeaders.Get("X-Contract-Key") != "former-header" || raw.ResponseHeaders.Get("X-Contract-Key") != "private-reply" {
		t.Fatal("redaction opt-out must preserve historical credential values")
	}
	revision := strings.NewReplacer("X-Contract-Key", "X-New-Key", "query/key", "new/key").Replace(historyContract)
	if err := os.WriteFile(filepath.Join(root, "contract.yaml"), []byte(revision), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".specmoor", "service.yaml"), []byte(startSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	masked := waitForHistory(t, root, 1)[0]
	if masked.Query != "query%2Fkey=[REDACTED]&query%2fkey=[REDACTED]&new%2Fkey=[REDACTED]&track=safe" ||
		masked.RequestHeaders.Get("X-Contract-Key") != "[REDACTED]" ||
		masked.ResponseHeaders.Get("X-Contract-Key") != "[REDACTED]" ||
		masked.RequestHeaders.Get("X-New-Key") != "[REDACTED]" || masked.RequestHeaders.Get("X-Track") != "safe" {
		t.Fatalf("history must mask earlier and current credential fields: %+v", masked)
	}
}

func TestHistoryFallsBackToStaticMaskingWithUnavailableContract(t *testing.T) {
	root := writeRuleService(t, startSettings+"history: {redactSensitive: false, captureBodies: true}\n", historyContract, historyRules)
	address := startService(t, root, nil)
	headers := http.Header{
		"Authorization":  {"private-auth"},
		"X-Contract-Key": {"private-header"},
		"Content-Type":   {"application/json"},
	}
	resp, body := exchange(t, address, http.MethodPost, "/members?query%2Fkey=private-query", headers,
		strings.NewReader(`{"name":{"private-payload":false}}`))
	checkProblem(t, resp, body, http.StatusBadRequest, "request-contract-violation")
	if strings.Contains(body, "private-") {
		t.Fatal("Problem Details exposed request data")
	}
	entry := waitForHistory(t, root, 1)[0]
	if entry.RequestHeaders.Get("X-Contract-Key") != "private-header" || entry.Query != "query%2Fkey=private-query" ||
		entry.InboundMode == nil || *entry.InboundMode != config.Strict || entry.OutboundMode != nil || entry.ValidationStatus != "failed" ||
		entry.RequestBody == nil || !strings.Contains(*entry.RequestBody, "private-payload") {
		t.Fatal("history did not preserve the opted-out metadata or validation outcome")
	}

	if err := os.WriteFile(filepath.Join(root, ".specmoor", "service.yaml"), []byte(startSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "contract.yaml")); err != nil {
		t.Fatal(err)
	}
	fallback := waitForHistory(t, root, 1)[0]
	if fallback.RequestHeaders.Get("Authorization") != "[REDACTED]" || fallback.RequestHeaders.Get("X-Contract-Key") != "" ||
		fallback.Query != "" || fallback.OperationAnchor != "createMember" || len(fallback.Violations) != 1 ||
		fallback.RequestBody != nil || fallback.ResponseBody != nil {
		t.Fatalf("unavailable Contract fallback left unclassifiable metadata or lost safe fields: %+v", fallback)
	}
}

func TestListLogsSupportsLimitAndOperationViolationFilters(t *testing.T) {
	root := writeRuleService(t, startSettings+"validation: {mode: warning}\n", historyContract, historyRules)
	opts := application.ListLogsOptions{StartDir: root}
	if entries, err := application.ListLogs(t.Context(), opts); err != nil || entries == nil || len(entries) != 0 {
		t.Fatalf("history before the first start = %+v, %v", entries, err)
	}
	address := startService(t, root, nil)
	headers := http.Header{"Content-Type": {"application/json"}}
	exchange(t, address, http.MethodPost, "/members?which=violation", headers, strings.NewReader(`{"name":false}`))
	waitForHistory(t, root, 1)
	exchange(t, address, http.MethodPost, "/members?which=passed", headers, strings.NewReader(`{"name":"Ada"}`))
	waitForHistory(t, root, 2)

	opts.Limit = 1
	if entries, err := application.ListLogs(t.Context(), opts); err != nil ||
		len(entries) != 1 || entries[0].Query != "which=passed" {
		t.Fatalf("limited history = %+v, %v", entries, err)
	}
	opts.Operation, opts.ViolationsOnly = "POST /members", true
	if entries, err := application.ListLogs(t.Context(), opts); err != nil ||
		len(entries) != 1 || entries[0].Query != "which=violation" {
		t.Fatalf("filtered history = %+v, %v", entries, err)
	}
	opts.Operation = "missing"
	if entries, err := application.ListLogs(t.Context(), opts); err != nil || len(entries) != 0 {
		t.Fatalf("history for absent Operation = %+v, %v", entries, err)
	}
}

func TestListLogsFindsHistoricalMethodPathAfterOperationIDIsAdded(t *testing.T) {
	const fallback = "POST /members"
	prior := strings.Replace(ruleContract, "      operationId: createMember\n", "", 1)
	root := writeRuleService(t, startSettings, prior, `version: 1
rules:
  - id: no-content
    enabled: true
    method: POST
    path: /members
    response: {status: 204}
`)
	headers := http.Header{"Content-Type": {"application/json"}}
	send := func(t *testing.T, address string) {
		t.Helper()
		resp, _ := exchange(t, address, http.MethodPost, "/members", headers, strings.NewReader(`{"name":"Ada"}`))
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("HTTP status = %d, want 204", resp.StatusCode)
		}
	}
	t.Run("prior Contract", func(t *testing.T) {
		send(t, startService(t, root, nil))
		waitForHistory(t, root, 1)
	})

	if err := os.WriteFile(filepath.Join(root, "contract.yaml"), []byte(ruleContract), 0o600); err != nil {
		t.Fatal(err)
	}
	address := startService(t, root, nil)
	send(t, address)
	waitForHistory(t, root, 2)
	exchange(t, address, http.MethodGet, "/missing", nil, nil)
	waitForHistory(t, root, 3)

	for _, tc := range []struct {
		filter string
		want   []string
	}{
		{fallback, []string{"createMember", fallback}},
		{"post /members", []string{"createMember", fallback}},
		{"createMember", []string{"createMember"}},
		{"missing", nil},
	} {
		entries, err := application.ListLogs(t.Context(), application.ListLogsOptions{StartDir: root, Operation: tc.filter})
		if err != nil {
			t.Fatal(err)
		}
		var anchors []string
		for _, entry := range entries {
			anchors = append(anchors, entry.OperationAnchor)
		}
		if !slices.Equal(anchors, tc.want) {
			t.Errorf("anchors for %q = %q, want %q", tc.filter, anchors, tc.want)
		}
	}
}

func waitForHistory(t *testing.T, root string, count int) []persistence.Entry {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		entries, err := application.ListLogs(t.Context(), application.ListLogsOptions{StartDir: root})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == count {
			return entries
		}
		if time.Now().After(deadline) {
			t.Fatalf("history contains %d entries, want %d", len(entries), count)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
