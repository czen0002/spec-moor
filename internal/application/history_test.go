package application_test

import (
	"net/http"
	"os"
	"path/filepath"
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
    operationId: createMember
    validationMode: disabled
    response:
      status: 200
      template: '{{toJson .Request.Body}}'
  - id: strict-echo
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
	if finding.Direction != "inbound" || finding.Pointer != "/name" || finding.Reason == "" ||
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
