package application_test

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
)

const reloadContract = `openapi: 3.1.0
info: {title: Reload, version: '1'}
paths:
  /items:
    get:
      operationId: items
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                $ref: ./status.yaml
`

func TestStartReloadsAfterReconciliationRejectsChangedFixture(t *testing.T) {
	root := reloadServiceFiles(t)
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	checkReloadResponse(t, address, `"active"`)
	old := holdReloadRequest(t, address)
	replaceReloadFile(t, filepath.Join(root, ".specmoor", "fixtures", "status.json"), `"repaired"`)
	rejected := awaitReload(t, events, "reload-rejected")
	if rejected.Reconciliation == nil || rejected.Reconciliation.ConflictCount != 1 {
		t.Fatalf("reload diagnostic = %+v, want one conflict", rejected)
	}
	checkReloadResponse(t, address, `"active"`)
	replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, repaired]\n")
	accepted := awaitReload(t, events, "reload-accepted")
	if accepted.Diff == nil || len(accepted.Diff.ImpactedRules) != 1 || accepted.Diff.ImpactedRules[0].RuleID != "status" {
		t.Fatalf("reload diff = %+v, want impact on the status Rule", accepted.Diff)
	}
	checkReloadResponse(t, address, `"repaired"`)
	old()
}

func holdReloadRequest(t *testing.T, address string) func() {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "GET /items HTTP/1.1\r\nHost: %s\r\nExpect: 100-continue\r\nContent-Length: 1\r\nConnection: close\r\n\r\n", address); err != nil {
		t.Fatal(err)
	}
	stream := bufio.NewReader(conn)
	response, err := http.ReadResponse(stream, nil)
	if err != nil || response.StatusCode != http.StatusContinue {
		t.Fatalf("waiting for request body: response = %v, err = %v", response, err)
	}
	return func() {
		t.Helper()
		if _, err := io.WriteString(conn, "x"); err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(stream, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || string(body) != `"active"` {
			t.Fatalf("in-flight request returned %d %s, err = %v", response.StatusCode, body, err)
		}
	}
}

func TestStartRecoversWhenNewContractDependencyIsRepaired(t *testing.T) {
	for _, defect := range []string{"missing", "malformed"} {
		t.Run(defect, func(t *testing.T) {
			root := reloadServiceFiles(t)
			dependency := filepath.Join(root, "new", "nested", "status.yaml")
			if defect == "malformed" {
				if err := os.MkdirAll(filepath.Dir(dependency), 0o700); err != nil {
					t.Fatal(err)
				}
				replaceReloadFile(t, dependency, "not: [valid")
			}
			events := make(chan application.Event, 8)
			address := startService(t, root, reloadReporter(events))

			replaceReloadFile(t, filepath.Join(root, "contract.yaml"), strings.ReplaceAll(reloadContract, "./status.yaml", "./new/nested/status.yaml"))
			rejected := awaitReload(t, events, "reload-rejected")
			if rejected.Reason != "contract-load-failed" {
				t.Fatalf("rejection reason = %q", rejected.Reason)
			}
			checkReloadResponse(t, address, `"active"`)

			if defect == "missing" {
				// The rejected Contract no longer references the active schema.
				replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, old-only]\n")
				awaitReload(t, events, "reload-rejected")
				checkReloadResponse(t, address, `"active"`)
			}
			if err := os.MkdirAll(filepath.Dir(dependency), 0o700); err != nil {
				t.Fatal(err)
			}
			replaceReloadFile(t, dependency, "type: string\nenum: [active]\n")
			awaitReload(t, events, "reload-accepted")
			checkReloadResponse(t, address, `"active"`)
		})
	}
}

func TestStartRecoversWhenMissingFixtureRootAndTargetAreCreated(t *testing.T) {
	root := reloadServiceFiles(t)
	dir := filepath.Join(root, ".specmoor", "fixtures")
	rulePath := filepath.Join(root, ".specmoor", "rules", "items.yaml")
	rule, err := os.ReadFile(rulePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-backup"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rulePath); err != nil {
		t.Fatal(err)
	}
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	replaceReloadFile(t, rulePath, string(rule))
	awaitReload(t, events, "reload-rejected")

	nested := filepath.Join(dir, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/missing.json", filepath.Join(dir, "status.json")); err != nil {
		t.Fatal(err)
	}
	awaitReload(t, events, "reload-rejected")
	replaceReloadFile(t, filepath.Join(nested, "missing.json"), `"active"`)
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"active"`)
}

func TestStartTracksFixtureTargetAfterItsDirectoryIsReplaced(t *testing.T) {
	root := reloadServiceFiles(t)
	dir := filepath.Join(root, ".specmoor", "fixtures")
	nested := filepath.Join(dir, "nested")
	target := filepath.Join(nested, "data.json")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "status.json"), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/data.json", filepath.Join(dir, "status.json")); err != nil {
		t.Fatal(err)
	}
	replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, changed]\n")
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))

	if err := os.Rename(nested, nested+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	replaceReloadFile(t, target, `"changed"`)
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"changed"`)

	replaceReloadFile(t, target, `"active"`)
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"active"`)

	if err := os.WriteFile(target, []byte(`"changed"`), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"changed"`)
}

func TestStartReconcilesWhenSemanticDiffIsUnavailable(t *testing.T) {
	root := reloadServiceFiles(t)
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	// The Contract loader accepts a numeric info.version, which the diff parser rejects.
	divergent := strings.Replace(reloadContract, "version: '1'", "version: 2", 1)
	replaceReloadFile(t, filepath.Join(root, "contract.yaml"), divergent)
	accepted := awaitReload(t, events, "reload-accepted")
	if accepted.Reconciliation == nil || !accepted.Reconciliation.Passed() ||
		!strings.Contains(strings.Join(accepted.Warnings, "\n"), "semantic diff unavailable") {
		t.Fatalf("reload event = %+v, want successful Reconciliation and a diff warning", accepted)
	}
	checkReloadResponse(t, address, `"active"`)
}

func TestStartKeepsExplicitFlagsAndStartupSettingsAcrossReloads(t *testing.T) {
	const initial = `version: 1
contract: ../contract.yaml
server: {host: "192.0.2.1", port: 9211}
generation: {seed: 7, ignoreExamples: true}
history: {maxEntries: 2}
`
	contract := strings.Replace(fallbackContract, "              examples:", "              example: example\n              examples:", 1)
	root := writeRuleService(t, initial, contract, "version: 1\nrules: []\n")
	var seed int64
	port, host, ignore := 0, "127.0.0.1", false
	events := make(chan application.Event, 8)
	ready := make(chan int64, 1)
	address := startServiceWithOptions(t, application.StartOptions{
		StartDir: root, Host: &host, Port: &port, Seed: &seed, IgnoreExamples: &ignore, Mode: config.Warning,
	}, func(event application.Event) {
		if event.Type == "listener-ready" {
			ready <- event.GenerationSeed
		}
		reloadReporter(events)(event)
	})
	baseSeed := <-ready
	if baseSeed == 0 || baseSeed == 7 {
		t.Fatalf("startup seed = %d, want process fallback", baseSeed)
	}
	checkExample := func() {
		t.Helper()
		response, body := exchange(t, address, "GET", "/sample", nil, nil)
		if response.StatusCode != http.StatusOK || body != `"example"` {
			t.Fatalf("response = HTTP %d %s, want the Contract example", response.StatusCode, body)
		}
	}
	checkExample()

	path := filepath.Join(root, ".specmoor", "service.yaml")
	replaceReloadFile(t, path, initial+"validation: {mode: disabled}\n")
	accepted := awaitReload(t, events, "reload-accepted")
	if len(accepted.Warnings) != 0 || accepted.GenerationSeed != baseSeed {
		t.Fatalf("reload with unchanged restart settings = %+v", accepted)
	}
	response, body := exchange(t, address, "GET", "/sample", http.Header{"Accept": {"text/xml"}}, nil)
	if response.StatusCode != http.StatusOK || body != `"example"` {
		t.Fatalf("warning mode after reload = HTTP %d %s", response.StatusCode, body)
	}

	updated := strings.NewReplacer("192.0.2.1", "192.0.2.2", "9211", "9212", "seed: 7", "seed: 22",
		"maxEntries: 2", "maxEntries: 50, captureBodies: true").Replace(initial)
	replaceReloadFile(t, path, updated)
	accepted = awaitReload(t, events, "reload-accepted")
	if accepted.GenerationSeed != baseSeed || len(accepted.Warnings) != 2 ||
		!strings.Contains(accepted.Warnings[0], "server") || !strings.Contains(accepted.Warnings[1], "history") {
		t.Fatalf("reload with changed restart settings = %+v", accepted)
	}
	checkExample()
	for deadline := time.Now().Add(time.Second); ; {
		logs, err := application.ListLogs(t.Context(), application.ListLogsOptions{StartDir: root})
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) > 2 {
			t.Fatalf("history exceeded startup retention limit: %d", len(logs))
		}
		if len(logs) == 2 {
			for _, entry := range logs {
				if entry.RequestBody != nil || entry.ResponseBody != nil || entry.InboundMode == nil || *entry.InboundMode != config.Warning {
					t.Fatalf("history settings or mode changed during reload: %+v", entry)
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("history did not record two requests")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func reloadServiceFiles(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"contract.yaml":          reloadContract,
		"status.yaml":            "type: string\nenum: [active]\n",
		".specmoor/service.yaml": startSettings,
		".specmoor/rules/items.yaml": `version: 1
rules:
  - id: status
    enabled: true
    operationId: items
    response: {status: 200, fixture: status.json, headers: {Content-Type: application/json}}
`,
		".specmoor/fixtures/status.json": `"active"`,
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func reloadReporter(events chan<- application.Event) func(application.Event) {
	return func(event application.Event) {
		switch event.Type {
		case "reload-accepted", "reload-rejected":
			events <- event
		}
	}
}

func awaitReload(t *testing.T, events <-chan application.Event, kind string) application.Event {
	t.Helper()
	select {
	case event := <-events:
		if event.Type != kind {
			t.Fatalf("event = %+v, want %s", event, kind)
		}
		return event
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", kind)
		return application.Event{}
	}
}

func checkReloadResponse(t *testing.T, address, want string) {
	t.Helper()
	response, body := exchange(t, address, "GET", "/items", nil, nil)
	if response.StatusCode != 200 || body != want {
		t.Fatalf("Service responded with HTTP %d %s, want HTTP 200 %s", response.StatusCode, body, want)
	}
}

func replaceReloadFile(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestStartReloadsContractReferenceWithAlternateSpelling(t *testing.T) {
	for _, test := range []struct {
		name, stored, reference string
	}{
		{"case", "status.yaml", "STATUS.yaml"},
		{"Unicode normalization", "café.yaml", "cafe\u0301.yaml"},
		{"Unicode case expansion", "straße.yaml", "STRASSE.yaml"},
		{"Unicode final sigma", "σ.yaml", "ς.yaml"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := reloadServiceFiles(t)
			stored := filepath.Join(root, test.stored)
			if stored != filepath.Join(root, "status.yaml") {
				if err := os.Rename(filepath.Join(root, "status.yaml"), stored); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(filepath.Join(root, test.reference)); os.IsNotExist(err) {
				t.Skip("filesystem distinguishes the alternate spelling")
			} else if err != nil {
				t.Fatal(err)
			}
			replaceReloadFile(t, filepath.Join(root, "contract.yaml"), strings.ReplaceAll(reloadContract, "./status.yaml", "./"+test.reference))
			events := make(chan application.Event, 8)
			address := startService(t, root, reloadReporter(events))
			checkReloadResponse(t, address, `"active"`)
			writeReloadFilePreservingMetadata(t, stored, "type: string\nenum: [denied]\n")
			awaitReload(t, events, "reload-rejected")
			checkReloadResponse(t, address, `"active"`)
		})
	}
}

func TestStartReloadsRuleThroughSymlinkAndParent(t *testing.T) {
	root := reloadServiceFiles(t)
	if err := os.MkdirAll(filepath.Join(root, "nested", "branch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/branch", filepath.Join(root, "bridge")); err != nil {
		t.Fatal(err)
	}
	ruleFile := filepath.Join(root, ".specmoor", "rules", "items.yaml")
	target := filepath.Join(root, "nested", "items.yaml")
	rule, err := os.ReadFile(ruleFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ruleFile, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../bridge/../items.yaml", ruleFile); err != nil {
		t.Fatal(err)
	}
	replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, second]\n")
	replaceReloadFile(t, filepath.Join(root, ".specmoor", "fixtures", "second.json"), `"second"`)
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	checkReloadResponse(t, address, `"active"`)
	writeReloadFilePreservingMetadata(t, target, strings.ReplaceAll(string(rule), "status.json", "second.json"))
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"second"`)
}

func TestStartReloadsAfterContractAncestorReplacement(t *testing.T) {
	root := reloadServiceFiles(t)
	deep := filepath.Join(root, "contract-sources", "deep")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	replaceReloadFile(t, filepath.Join(deep, "contract.yaml"), reloadContract)
	replaceReloadFile(t, filepath.Join(deep, "status.yaml"), "type: string\nenum: [active]\n")
	replaceReloadFile(t, filepath.Join(root, ".specmoor", "service.yaml"), strings.ReplaceAll(startSettings, "../contract.yaml", "../contract-sources/deep/contract.yaml"))
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	checkReloadResponse(t, address, `"active"`)
	if err := os.Rename(filepath.Dir(deep), filepath.Dir(deep)+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	replaceReloadFile(t, filepath.Join(deep, "contract.yaml"), reloadContract)
	replaceReloadFile(t, filepath.Join(deep, "status.yaml"), "type: string\nenum: [active, changed]\n")
	awaitReload(t, events, "reload-accepted")
}

func TestStartRecoversWhenContractDirectoryPermissionsAreRepaired(t *testing.T) {
	root := reloadServiceFiles(t)
	dir := filepath.Join(root, "inaccessible")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	contractFile := filepath.Join(dir, "contract.yaml")
	replaceReloadFile(t, contractFile, reloadContract)
	replaceReloadFile(t, filepath.Join(dir, "status.yaml"), "type: string\nenum: [active]\n")
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := os.ReadFile(contractFile); err == nil {
		t.Skip("directory remains accessible")
	}
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	replaceReloadFile(t, filepath.Join(root, ".specmoor", "service.yaml"), strings.ReplaceAll(startSettings, "../contract.yaml", "../inaccessible/contract.yaml"))
	rejected := awaitReload(t, events, "reload-rejected")
	if rejected.Reason != "contract-load-failed" {
		t.Fatalf("rejection reason = %q", rejected.Reason)
	}
	checkReloadResponse(t, address, `"active"`)
	select {
	case event := <-events:
		t.Fatalf("unchanged permissions triggered another reload: %+v", event)
	case <-time.After(1200 * time.Millisecond):
	}
	replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, old-only]\n")
	awaitReload(t, events, "reload-rejected")
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	awaitReload(t, events, "reload-accepted")
}

func TestStartReloadsFixtureResolvedThroughSymlinkAndParent(t *testing.T) {
	for _, inLinkTarget := range []bool{false, true} {
		name := "parent component in Rule"
		if inLinkTarget {
			name = "parent component in symlink target"
		}
		t.Run(name, func(t *testing.T) {
			checkFixtureParentReload(t, inLinkTarget)
		})
	}
}

func checkFixtureParentReload(t *testing.T, inLinkTarget bool) {
	root := reloadServiceFiles(t)
	dir := filepath.Join(root, ".specmoor", "fixtures")
	if err := os.MkdirAll(filepath.Join(dir, "nested", "branch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/branch", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	fixture := "alias/../status.json"
	if inLinkTarget {
		fixture = "status-link.json"
		if err := os.Symlink("alias/../status.json", filepath.Join(dir, fixture)); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dir, "nested", "status.json")
	replaceReloadFile(t, target, `"active"`)
	replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, second]\n")
	ruleFile := filepath.Join(root, ".specmoor", "rules", "items.yaml")
	rule, err := os.ReadFile(ruleFile)
	if err != nil {
		t.Fatal(err)
	}
	replaceReloadFile(t, ruleFile, strings.ReplaceAll(string(rule), "fixture: status.json", "fixture: "+fixture))
	events := make(chan application.Event, 8)
	address := startService(t, root, reloadReporter(events))
	checkReloadResponse(t, address, `"active"`)
	writeReloadFilePreservingMetadata(t, target, `"second"`)
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"second"`)
}

func writeReloadFilePreservingMetadata(t *testing.T, path, content string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(content)) != info.Size() {
		t.Fatalf("test edit changes file size from %d to %d", info.Size(), len(content))
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func TestRuleActivationWatchRepair(t *testing.T) {
	root := reloadServiceFiles(t)
	dir := filepath.Join(root, ".specmoor")
	path := filepath.Join(dir, "rules", "draft.yaml")
	const draft = `version: 1
rules:
  - {id: draft, enabled: false, priority: 2, operationId: items, response: {status: 200, fixture: draft.json}}
`
	replaceReloadFile(t, path, draft)
	replaceReloadFile(t, filepath.Join(root, "status.yaml"), "type: string\nenum: [active, draft]\n")
	events := make(chan application.Event, 8)
	address := startService(t, root, func(event application.Event) {
		switch event.Type {
		case "startup-diagnostics", "reload-accepted", "reload-rejected":
			events <- event
		}
	})
	startup := awaitReload(t, events, "startup-diagnostics")
	if startup.Reconciliation == nil || !startup.Reconciliation.Passed() || len(startup.Reconciliation.Violations) != 1 || startup.Reconciliation.Violations[0].Code != "missing-fixture" {
		t.Fatalf("startup = %+v", startup)
	}
	checkReloadResponse(t, address, `"active"`)
	fixture := filepath.Join(dir, "fixtures", "draft.json")
	replaceReloadFile(t, fixture, `"invalid"`)
	advisory := awaitReload(t, events, "reload-accepted")
	if advisory.Reconciliation == nil || !advisory.Reconciliation.Passed() || len(advisory.Reconciliation.Violations) != 1 || advisory.Reconciliation.Violations[0].Code != "body" {
		t.Fatalf("draft after Fixture edit = %+v", advisory)
	}
	replaceReloadFile(t, path, strings.Replace(draft, "enabled: false", "enabled: true", 1))
	rejected := awaitReload(t, events, "reload-rejected")
	if rejected.Reconciliation == nil || rejected.Reconciliation.ConflictCount != 1 {
		t.Fatalf("reactivation = %+v", rejected)
	}
	checkReloadResponse(t, address, `"active"`)
	// Disabling the Rule allows the unresolved Fixture to remain in the active watch set.
	replaceReloadFile(t, path, draft)
	awaitReload(t, events, "reload-accepted")
	if err := os.Remove(fixture); err != nil {
		t.Fatal(err)
	}
	unresolved := awaitReload(t, events, "reload-accepted")
	if unresolved.Reconciliation == nil || len(unresolved.Reconciliation.Violations) != 1 || unresolved.Reconciliation.Violations[0].Code != "missing-fixture" {
		t.Fatalf("missing Fixture: %+v", unresolved)
	}
	replaceReloadFile(t, path, strings.Replace(draft, "enabled: false", "enabled: true", 1))
	missing := awaitReload(t, events, "reload-rejected")
	if missing.Reason != "service-load-failed" {
		t.Fatalf("missing enabled Fixture: %+v", missing)
	}
	checkReloadResponse(t, address, `"active"`)
	old := holdReloadRequest(t, address)
	replaceReloadFile(t, fixture, `"draft"`)
	awaitReload(t, events, "reload-accepted")
	checkReloadResponse(t, address, `"draft"`)
	old()
}
