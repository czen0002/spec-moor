package commands_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/persistence"
	"github.com/czen/specmoor/internal/testgit"
)

const flightService = "../../../testdata/e2e/flight-service"

var binary string

func TestMain(m *testing.M) {
	os.Exit(testMain(m))
}

func testMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "specmoor-cli-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	binary = filepath.Join(dir, "specmoor")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	built := exec.Command("go", "build", "-ldflags", "-X main.version=9.8.7-test", "-o", binary, "..")
	built.Env = append(os.Environ(), "CGO_ENABLED=0")
	built.Stdout, built.Stderr = os.Stdout, os.Stderr
	if err := built.Run(); err != nil {
		return 1
	}
	return m.Run()
}

func runCLI(t *testing.T, dir string, wantCode int, args ...string) (string, string) {
	t.Helper()
	return runCLIInput(t, dir, nil, wantCode, args...)
}

func runCLIInput(t *testing.T, dir string, stdin io.Reader, wantCode int, args ...string) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantCode {
		t.Fatalf("specmoor %v: want exit %d, got %v\nstdout: %s\nstderr: %s", args, wantCode, err, &stdout, &stderr)
	}
	return stdout.String(), stderr.String()
}

func TestInitAndVersion(t *testing.T) {
	dir := copyFlightContract(t)
	contractPath := filepath.Join("openapi", "api.yaml")
	original := read(t, filepath.Join(dir, contractPath))
	originalSchema := read(t, filepath.Join(dir, "openapi", "schemas.json"))
	out, stderr := runCLI(t, dir, 0, "--version")
	if !strings.Contains(out, "9.8.7-test") || stderr != "" {
		t.Fatalf("version stdout=%q stderr=%q", out, stderr)
	}
	args := []string{"--config", "other-config", "init", "--contract", contractPath}
	runCLI(t, dir, 0, args...)
	cfg := filepath.Join(dir, "other-config")
	service := filepath.Join(cfg, "service.yaml")
	starter := read(t, service)
	if !strings.Contains(starter, "name: Flight Booking Service") || !strings.Contains(starter, "../openapi/api.yaml") {
		t.Fatalf("starter configuration: %s", starter)
	}
	if read(t, filepath.Join(cfg, ".gitignore")) != ".local/\n" {
		t.Fatal("history directory must be ignored")
	}
	for _, name := range []string{"rules", "fixtures"} {
		if info, err := os.Stat(filepath.Join(cfg, name)); err != nil || !info.IsDir() {
			t.Fatalf("missing %s directory: %v", name, err)
		}
	}
	write(t, service, "preserve this configuration\n")
	runCLI(t, dir, 2, args...)
	if read(t, service) != "preserve this configuration\n" {
		t.Fatal("init replaced service.yaml without --force")
	}
	runCLI(t, dir, 0, append(args, "--force")...)
	if read(t, service) != starter || read(t, filepath.Join(dir, contractPath)) != original ||
		read(t, filepath.Join(dir, "openapi", "schemas.json")) != originalSchema {
		t.Fatal("forced init changed the starter or Contract bytes")
	}

	write(t, filepath.Join(dir, contractPath), strings.Replace(original, "title: Flight Booking Service", `title: " "`, 1))
	runCLI(t, dir, 0, append(args, "--force")...)
	if fallback := read(t, service); !strings.Contains(fallback, "name: api\n") {
		t.Fatalf("starter configuration with a blank Contract title: %s", fallback)
	}
}

func copyFlightContract(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"api.yaml", "schemas.json"} {
		path := filepath.Join("openapi", name)
		write(t, filepath.Join(dir, path), read(t, filepath.Join(flightService, path)))
	}
	return dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

type reconciliationJSON struct {
	ConflictCount int
	OrphanedRules []struct {
		RuleID, OperationAnchor   string
		SuggestedOperationAnchors []string
	}
	Violations []struct {
		RuleID, OperationAnchor, Code, Reason, Severity, Pointer, SpecFile string
		SpecLine, SpecColumn                                               int
	}
	MigrationHints []struct {
		RuleID, OperationAnchor, SuggestedOperationAnchor string
	}
	AmbiguityWarnings []struct {
		OperationAnchor string
		RuleIDs         []string
		Priority        int
	}
}

func TestValidate(t *testing.T) {
	dir := copyFlightContract(t)
	runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
	installFlightRules(t, dir)
	out, diag := runCLI(t, dir, 0, "validate", "--format", "json")
	report := struct {
		Mode, Contract string
		Passed         bool
		reconciliationJSON
	}{}
	decode(t, out, &report)
	if diag != "" || report.Mode != "warning" || !strings.HasSuffix(filepath.ToSlash(report.Contract), "/openapi/api.yaml") ||
		!report.Passed || report.ConflictCount != 0 || report.OrphanedRules == nil || report.Violations == nil ||
		report.MigrationHints == nil || report.AmbiguityWarnings == nil {
		t.Fatalf("validate stdout=%s stderr=%s", out, diag)
	}
	nested := filepath.Join(dir, "openapi")
	out, _ = runCLI(t, nested, 0, "validate", "--mode", "disabled", "--format", "json")
	decode(t, out, &report)
	if report.Mode != "disabled" || !report.Passed {
		t.Fatalf("validate from a child directory with explicit mode: %s", out)
	}
	rulePath := filepath.Join(dir, ".specmoor/rules/bookings.yaml")
	rules := read(t, rulePath)
	_, definition, _ := strings.Cut(rules, "rules:\n")
	write(t, rulePath, rules+strings.Replace(definition, "id: booking-confirmed", "id: duplicate-confirmed", 1))
	out, diag = runCLI(t, dir, 0, "validate", "--format", "json")
	decode(t, out, &report)
	if !strings.Contains(diag, "identical matchers") || len(report.AmbiguityWarnings) != 1 {
		t.Fatalf("duplicate matcher stdout=%s stderr=%s", out, diag)
	}
	warning := report.AmbiguityWarnings[0]
	if warning.OperationAnchor != "createBooking" || warning.Priority != 0 || strings.Join(warning.RuleIDs, ",") != "booking-confirmed,duplicate-confirmed" {
		t.Fatalf("matcher warning: %+v", warning)
	}
	write(t, rulePath, rules+`  - id: missing
    enabled: true
    method: POST
    path: /old/bookings
    response: {status: 200}
  - id: by-path
    enabled: true
    method: GET
    path: /status
    response: {status: 200, body: ready}
`)
	out, diag = runCLI(t, dir, 1, "validate", "--format", "json")
	decode(t, out, &report)
	if diag != "" || report.Passed || report.ConflictCount != 1 ||
		len(report.OrphanedRules) != 1 || len(report.MigrationHints) != 1 || len(report.AmbiguityWarnings) != 0 {
		t.Fatalf("orphan and migration stdout=%s stderr=%s", out, diag)
	}
	orphan := report.OrphanedRules[0]
	hint := report.MigrationHints[0]
	if orphan.RuleID != "missing" || orphan.OperationAnchor != "POST /old/bookings" ||
		strings.Join(orphan.SuggestedOperationAnchors, ",") != "createBooking" ||
		hint.RuleID != "by-path" || hint.OperationAnchor != "GET /status" || hint.SuggestedOperationAnchor != "getStatus" {
		t.Fatalf("orphan %+v migration hint %+v", orphan, hint)
	}
}

func installFlightRules(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"service.yaml", "rules/bookings.yaml", "fixtures/booking-confirmed.json"} {
		path := filepath.Join(".specmoor", name)
		write(t, filepath.Join(dir, path), read(t, filepath.Join(flightService, path)))
	}
}

func decode(t *testing.T, output string, destination any) {
	t.Helper()
	if err := json.Unmarshal([]byte(output), destination); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, output)
	}
}

func TestFlightService(t *testing.T) {
	dir := copyFlightContract(t)
	testgit.Init(t, dir)
	testgit.Run(t, dir, "add", "openapi")
	testgit.Run(t, dir, "commit", "-qm", "Commit original Contract with query security")
	runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
	installFlightRules(t, dir)
	out, diag := runCLI(t, dir, 0, "logs", "--format", "json")
	if strings.TrimSpace(out) != `{"entries":[]}` || diag != "" {
		t.Fatalf("absent history stdout=%s stderr=%s", out, diag)
	}

	server := startCLI(t, dir, "--watch", "--port", "0")
	address := server.event(t, "listener-ready").Address
	assertBooking(t, address)
	const credential = "synthetic-flight-key"
	out, mediaType := request(t, http.MethodPost, address, "/bookings?api_key="+credential, `{"flight":9}`, 400)
	problem := struct {
		Type, OperationAnchor string
		Status                int
		Violations            []struct{ Direction, Pointer, Reason string }
	}{}
	decode(t, out, &problem)
	if mediaType != "application/problem+json" || problem.Status != 400 || problem.OperationAnchor != "createBooking" ||
		!strings.HasSuffix(problem.Type, "/request-contract-violation") || len(problem.Violations) != 1 ||
		problem.Violations[0].Pointer != "/flight" || problem.Violations[0].Direction != "inbound" ||
		strings.Contains(out, credential) || strings.Contains(out, `{"flight":9}`) {
		t.Fatalf("HTTP 400 (%q): %s", mediaType, out)
	}

	request(t, http.MethodGet, address, "/status?detail=bad", "", 200)
	request(t, http.MethodGet, address, "/status", "", 200)

	history := struct {
		Entries []struct {
			ID, StatusCode, DurationMs                                                                       int
			Timestamp, Method, Path, Query, OperationAnchor, MatchedRuleId, ResponseSource, ValidationStatus string
			InboundValidationMode, OutboundValidationMode                                                    json.RawMessage
			RequestBody, ResponseBody                                                                        json.RawMessage
			Violations                                                                                       []struct {
				Direction, Reason, Pointer, SpecFile string
				SpecLine, SpecColumn                 int
			}
		}
	}{}
	deadline := time.Now().Add(8 * time.Second)
	for {
		out, diag = runCLI(t, dir, 0, "logs", "--format", "json")
		decode(t, out, &history)
		if len(history.Entries) == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for committed history: %s", out)
		}
		time.Sleep(30 * time.Millisecond)
	}
	newestID := history.Entries[0].ID
	out, diag = runCLI(t, dir, 0, "logs", "--format", "json", "--limit", "1")
	decode(t, out, &history)
	if diag != "" || len(history.Entries) != 1 || history.Entries[0].ID != newestID {
		t.Fatalf("logs --limit 1: stdout=%s stderr=%s", out, diag)
	}
	out, diag = runCLI(t, dir, 0, "logs", "--format", "json", "--violations-only")
	decode(t, out, &history)
	if diag != "" || len(history.Entries) != 2 || len(history.Entries[0].Violations) == 0 ||
		len(history.Entries[1].Violations) == 0 || history.Entries[0].OperationAnchor == history.Entries[1].OperationAnchor {
		t.Fatalf("logs --violations-only: stdout=%s stderr=%s", out, diag)
	}
	out, diag = runCLI(t, dir, 0, "logs", "--format", "json", "--operation", "POST /bookings")
	decode(t, out, &history)
	if diag != "" || len(history.Entries) != 2 || history.Entries[0].OperationAnchor != "createBooking" ||
		history.Entries[1].OperationAnchor != "createBooking" || history.Entries[0].StatusCode == history.Entries[1].StatusCode {
		t.Fatalf("logs --operation: stdout=%s stderr=%s", out, diag)
	}

	out, diag = runCLI(t, dir, 0, "logs", "--violations-only", "--operation", "POST /bookings", "--limit", "1", "--format", "json")
	decode(t, out, &history)
	if len(history.Entries) != 1 {
		t.Fatalf("filtered logs stdout=%s stderr=%s", out, diag)
	}
	entry := history.Entries[0]
	_, timestampErr := time.Parse(time.RFC3339, entry.Timestamp)
	if diag != "" || entry.ID <= 0 || timestampErr != nil ||
		entry.Method != "POST" || entry.Path != "/bookings" || entry.Query != "api_key=[REDACTED]" ||
		entry.OperationAnchor != "createBooking" || entry.MatchedRuleId != "" || entry.ResponseSource != "error" ||
		entry.StatusCode != 400 || entry.DurationMs < 0 || string(entry.InboundValidationMode) != `"strict"` ||
		string(entry.OutboundValidationMode) != "null" || entry.ValidationStatus != "failed" || len(entry.Violations) != 1 ||
		entry.Violations[0].Pointer != "/flight" || entry.Violations[0].Direction != "inbound" ||
		entry.Violations[0].Reason == "" || entry.RequestBody != nil || entry.ResponseBody != nil ||
		strings.Contains(out, credential) {
		t.Fatalf("logs stdout=%s stderr=%s", out, diag)
	}
	db := filepath.Join(dir, ".specmoor", ".local", "history.db")
	persisted, err := persistence.List(t.Context(), db, persistence.ListOptions{Operation: "createBooking", ViolationsOnly: true, Limit: 1})
	if err != nil || len(persisted) != 1 || persisted[0].ID != int64(entry.ID) || persisted[0].Query != entry.Query ||
		persisted[0].RequestBody != nil || persisted[0].ResponseBody != nil {
		t.Fatalf("persisted history: %+v, error: %v", persisted, err)
	}

	schemaPath := filepath.Join(dir, "openapi", "schemas.json")
	write(t, schemaPath, strings.Replace(read(t, schemaPath), `"confirmed", `, "", 1))
	event := server.event(t, "reload-rejected")
	if event.Reason != "reconciliation-conflict" || event.Reconciliation == nil || event.Reconciliation.ConflictCount != 1 {
		t.Fatalf("reload rejection: %+v", event)
	}
	assertBooking(t, address)
	out, diag = runCLI(t, dir, 1, "start", "--port", "0", "--watch=false")
	if out != "" || !strings.Contains(diag, "1 conflict") || strings.Contains(diag, "listener-ready") {
		t.Fatalf("fresh start stdout=%s stderr=%s", out, diag)
	}
	out, diag = runCLI(t, dir, 1, "validate", "--format", "json")
	report := struct {
		Passed bool
		reconciliationJSON
	}{}
	decode(t, out, &report)
	if diag != "" || report.Passed || report.ConflictCount != 1 || len(report.Violations) != 1 {
		t.Fatalf("validate conflicts stdout=%s stderr=%s", out, diag)
	}
	issue := report.Violations[0]
	if issue.RuleID != "booking-confirmed" || issue.OperationAnchor != "createBooking" || issue.Severity != "conflict" ||
		issue.Pointer != "/status" || issue.Reason == "" || issue.Code == "" {
		t.Fatalf("reconciliation issue: %+v", issue)
	}
	verifyDiff(t, dir)
	server.stop(t)
}

func assertBooking(t *testing.T, address string) {
	t.Helper()
	out, mediaType := request(t, http.MethodPost, address, "/bookings?api_key=synthetic-flight-key", `{"flight":"VA834"}`, 200)
	if strings.TrimSpace(out) != `{"status":"confirmed"}` || mediaType != "application/json" {
		t.Fatalf("booking response (%q): %s", mediaType, out)
	}
}

func request(t *testing.T, method, address, path, body string, status int) (string, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+address+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status {
		t.Fatalf("%s %s: want HTTP %d, got %s: %s (%v)", method, path, status, response.Status, data, err)
	}
	return string(data), response.Header.Get("Content-Type")
}

type cliEvent struct {
	Type, Address, Reason string
	GenerationSeed        int64
	Warnings              []string
	Reconciliation        *reconciliationJSON
}

type serverProcess struct {
	cmd            *exec.Cmd
	events         <-chan string
	done           chan struct{}
	err            error
	stdout, stderr bytes.Buffer
}

func startCLI(t *testing.T, dir string, args ...string) *serverProcess {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, binary, append([]string{"start"}, args...)...)
	cmd.Dir = dir
	process := &serverProcess{cmd: cmd, done: make(chan struct{})}
	cmd.Stdout = &process.stdout
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	events := make(chan string, 32)
	process.events = events
	go func() {
		defer close(process.done)
		defer close(events)
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			process.stderr.WriteString(line + "\n")
			select {
			case events <- line:
			case <-ctx.Done():
			}
		}
		process.err = cmd.Wait()
	}()
	t.Cleanup(func() {
		cancel()
		<-process.done
	})
	return process
}

func (p *serverProcess) event(t *testing.T, kind string) cliEvent {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case line, ok := <-p.events:
			if !ok {
				<-p.done
				t.Fatalf("waiting for %s: %v\nstdout: %s\nstderr: %s", kind, p.err, &p.stdout, &p.stderr)
			}
			var event cliEvent
			decode(t, line, &event)
			if event.Type == kind {
				return event
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s", kind)
		}
	}
}

func (p *serverProcess) stop(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
		if p.err != nil || p.stdout.Len() != 0 {
			t.Fatalf("start shutdown: %v\nstdout: %s\nstderr: %s", p.err, &p.stdout, &p.stderr)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}

func verifyDiff(t *testing.T, dir string) {
	t.Helper()
	args := []string{"diff", "--base", "HEAD", "--format", "json"}
	out, diag := runCLI(t, dir, 1, append(args, "--fail-on-conflict")...)
	type location struct {
		SpecFile             string
		SpecLine, SpecColumn int
	}
	var report struct {
		Base, Revision               string
		BreakingCount, ConflictCount int
		Changes                      []struct {
			Code, Summary                  string
			Breaking                       bool
			OperationAnchors               []string
			BaseLocation, RevisionLocation *location
		}
		ImpactedRules []struct {
			RuleID, OperationAnchor string
			ChangeIndexes           []int
		}
		Reconciliation reconciliationJSON
	}
	decode(t, out, &report)
	if diag != "" || report.Base != testgit.Run(t, dir, "rev-parse", "HEAD") ||
		!strings.HasSuffix(filepath.ToSlash(report.Revision), "/openapi/api.yaml") ||
		report.BreakingCount != 0 || report.ConflictCount != 1 || report.Reconciliation.ConflictCount != 1 ||
		report.Reconciliation.OrphanedRules == nil || report.Reconciliation.MigrationHints == nil ||
		report.Reconciliation.AmbiguityWarnings == nil || len(report.Reconciliation.Violations) != 1 ||
		len(report.Changes) == 0 || len(report.ImpactedRules) != 1 {
		t.Fatalf("diff stdout=%s stderr=%s", out, diag)
	}
	impact := report.ImpactedRules[0]
	if impact.RuleID != "booking-confirmed" || impact.OperationAnchor != "createBooking" || len(impact.ChangeIndexes) == 0 {
		t.Fatalf("impacted Rule: %+v", impact)
	}
	var referencesSchema bool
	for _, index := range impact.ChangeIndexes {
		if index < 0 || index >= len(report.Changes) {
			t.Fatalf("invalid change index %d", index)
		}
		change := report.Changes[index]
		if change.Code == "" || change.Summary == "" || change.Breaking ||
			!strings.Contains(strings.Join(change.OperationAnchors, ","), "createBooking") {
			t.Fatalf("invalid linked change: %+v", change)
		}
		loc := change.RevisionLocation
		if loc != nil && filepath.Base(loc.SpecFile) == "schemas.json" && loc.SpecLine > 0 && loc.SpecColumn > 0 {
			referencesSchema = true
		}
	}
	if !referencesSchema {
		t.Fatalf("missing schema coordinates: %s", out)
	}
	same, diag := runCLI(t, dir, 0, args...)
	if out != same || diag != "" {
		t.Fatalf("fail-on-conflict changed the report: stdout=%s stderr=%s", same, diag)
	}
	same, diag = runCLI(t, dir, 0, append(args, "--fail-on-breaking")...)
	if out != same || diag != "" {
		t.Fatalf("nonbreaking diff failed: stdout=%s stderr=%s", same, diag)
	}
}

func TestExplicitStartOverridesSurviveReload(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	path := filepath.Join(dir, ".specmoor", "service.yaml")
	startup := strings.Replace(read(t, path), "127.0.0.1", "unused.invalid", 1)
	write(t, path, startup)

	server := startCLI(t, dir, "--host", "127.0.0.1", "--port", "0", "--seed", "0", "--mode", "disabled", "--ignore-examples=false")
	ready := server.event(t, "listener-ready")
	host, port, err := net.SplitHostPort(ready.Address)
	if err != nil || host != "127.0.0.1" || port == "8080" || ready.GenerationSeed == 0 || ready.GenerationSeed == 42 {
		t.Fatalf("listener with explicit overrides: %+v, %v", ready, err)
	}
	out, _ := request(t, http.MethodGet, ready.Address, "/status?detail=bad", "", 200)
	if strings.TrimSpace(out) != `"example"` {
		t.Fatalf("explicit false should retain Contract examples: %s", out)
	}
	request(t, http.MethodPost, ready.Address, "/bookings?api_key=test", `{"flight":4}`, 400)

	candidate := strings.NewReplacer("seed: 42", "seed: 43", "mode: warning", "mode: strict",
		"unused.invalid", "also-unused.invalid", "port: 8080", "port: 8081").Replace(startup)
	write(t, path, candidate)
	accepted := server.event(t, "reload-accepted")
	if accepted.GenerationSeed != ready.GenerationSeed || !strings.Contains(strings.Join(accepted.Warnings, "\n"), "require restart") {
		t.Fatalf("reload lost startup overrides: %+v", accepted)
	}
	out, _ = request(t, http.MethodGet, ready.Address, "/status?detail=bad", "", 200)
	if strings.TrimSpace(out) != `"example"` {
		t.Fatalf("reload ignored explicit false: %s", out)
	}
	server.stop(t)
}

func TestCommandErrors(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	for _, args := range [][]string{
		{"init"}, {"start", "--port", "65536"}, {"start", "--mode", ""},
		{"validate", "--mode", "typo"}, {"validate", "--format", "yaml"},
		{"diff", "--mode", "strict"}, {"logs", "--limit", "no"}, {"logs", "--limit", "-1"},
		{"logs", "--config", "missing"}, {"unknown-command"},
	} {
		out, diag := runCLI(t, dir, 2, args...)
		if out != "" || diag == "" {
			t.Fatalf("%v stdout=%s stderr=%s", args, out, diag)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	out, diag := runCLI(t, dir, 2, "start", "--host", "127.0.0.1", "--port", port)
	if out != "" || !strings.Contains(diag, "listen for Service") || strings.Contains(diag, "listener-ready") {
		t.Fatalf("bind failure stdout=%s stderr=%s", out, diag)
	}
	path := filepath.Join(dir, "openapi", "api.yaml")
	original := read(t, path)
	write(t, path, "openapi: 3.0.3\ninfo: [raw-malformed-contract")
	for _, args := range [][]string{{"init", "--contract", path, "--force"}, {"validate", "--format", "json"}, {"start"}} {
		out, diag := runCLI(t, dir, 2, args...)
		if out != "" || !strings.Contains(diag, "Contract") || strings.Contains(diag, "raw-malformed-contract") {
			t.Fatalf("%v stdout=%s stderr=%s", args, out, diag)
		}
	}
	write(t, path, original)
	rulePath := filepath.Join(dir, ".specmoor", "rules", "bookings.yaml")
	rules := read(t, rulePath)
	for _, tc := range []struct{ rules, message string }{
		{strings.Replace(rules, "    response:", "    match:\n      query:\n        option:\n          regex: '['\n    response:", 1), "regex"},
		{strings.Replace(rules, "fixture: booking-confirmed.json", `template: "{{ privateTemplateSource"`, 1), "invalid response template"},
	} {
		write(t, rulePath, tc.rules)
		out, diag := runCLI(t, dir, 2, "validate", "--format", "json")
		if out != "" || !strings.Contains(diag, tc.message) || strings.Contains(diag, "privateTemplateSource") {
			t.Fatalf("%s stdout=%s stderr=%s", tc.message, out, diag)
		}
	}
	write(t, rulePath, strings.Replace(rules, "fixture: booking-confirmed.json", `template: "{{ .Request.Query }}"`, 1))
	runCLI(t, dir, 0, "validate", "--format", "json")
	server := startCLI(t, dir, "--port", "0", "--watch=false")
	ready := server.event(t, "listener-ready")
	out, mediaType := request(t, http.MethodPost, ready.Address, "/bookings?api_key=private-test-key", `{"flight":"VA834"}`, 500)
	if mediaType != "application/problem+json" || !strings.Contains(out, "template-render-failed") ||
		strings.Contains(out, "private-test-key") || strings.Contains(out, "VA834") || strings.Contains(out, "Request.Query") {
		t.Fatalf("template failure (%q): %s", mediaType, out)
	}
	server.stop(t)
}

func TestGitRefErrors(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	testgit.Init(t, dir)
	testgit.Run(t, dir, "add", "openapi")
	testgit.Run(t, dir, "commit", "-qm", "Commit original Contract")
	for _, tc := range []struct{ base, diagnostic string }{
		{"--exec=id", `invalid Git ref "--exec=id"`},
		{"ref-does-not-exist", `resolve Git ref "ref-does-not-exist" to a commit`},
	} {
		out, diag := runCLI(t, dir, 2, "diff", "--base="+tc.base)
		if out != "" || !strings.Contains(diag, tc.diagnostic) || !strings.Contains(diag, "--base <file-path>") {
			t.Fatalf("invalid Git ref %q: stdout=%s stderr=%s", tc.base, out, diag)
		}
	}

	t.Setenv("PATH", t.TempDir())
	out, diag := runCLI(t, dir, 2, "diff")
	if out != "" || !strings.Contains(diag, "discover Git repository") || !strings.Contains(diag, "--base <file-path>") {
		t.Fatalf("Git unavailable: stdout=%s stderr=%s", out, diag)
	}
}

func TestUnreadableGitBaseline(t *testing.T) {
	for _, tc := range []struct {
		name, replacement, diagnostic string
		commitRoot                    bool
	}{
		{"missing root", "", "missing Contract source", false},
		{"missing dependency", "", "missing Contract source", true},
		{"malformed root", "openapi: 3.0.3\ninfo: [private-baseline-source", "could not load Contract", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyFlightContract(t)
			installFlightRules(t, dir)
			testgit.Init(t, dir)
			path := filepath.Join(dir, "openapi", "api.yaml")
			original := read(t, path)
			if tc.replacement != "" {
				write(t, path, tc.replacement)
			}
			if tc.commitRoot {
				testgit.Run(t, dir, "add", "openapi/api.yaml")
			}
			testgit.Run(t, dir, "commit", "--allow-empty", "-qm", "Commit unreadable baseline")
			write(t, path, original)

			out, diag := runCLI(t, dir, 2, "diff", "--format", "json")
			if out != "" || !strings.Contains(diag, `Git baseline Contract at "HEAD"`) ||
				!strings.Contains(diag, "--base <file-path>") || !strings.Contains(diag, tc.diagnostic) ||
				strings.Contains(diag, "private-baseline-source") {
				t.Fatalf("unreadable Git baseline: stdout=%s stderr=%s", out, diag)
			}
		})
	}
}

func TestDiffWithParserDivergence(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	testgit.Init(t, dir)
	testgit.Run(t, dir, "add", "openapi")
	testgit.Run(t, dir, "commit", "-qm", "Commit original Contract")
	path := filepath.Join(dir, "openapi", "api.yaml")
	original := read(t, path)
	divergent := strings.Replace(original, "version: 1.0.0", "version: 8273146", 1)
	write(t, path, divergent)
	runCLI(t, dir, 0, "validate")

	out, diag := runCLI(t, dir, 2, "diff", "--format", "json")
	if out != "" || !strings.Contains(diag, "could not compare captured Contracts") ||
		!strings.Contains(diag, testgit.Run(t, dir, "rev-parse", "HEAD")) ||
		strings.Contains(diag, "--base <file-path>") || strings.Contains(diag, "8273146") {
		t.Fatalf("revision parser disagreement: stdout=%s stderr=%s", out, diag)
	}

	testgit.Run(t, dir, "add", "openapi/api.yaml")
	testgit.Run(t, dir, "commit", "-qm", "Commit Contract with numeric info.version")
	write(t, path, original)
	out, diag = runCLI(t, dir, 2, "diff", "--format", "json")
	if out != "" || !strings.Contains(diag, "Git baseline Contract") ||
		!strings.Contains(diag, testgit.Run(t, dir, "rev-parse", "HEAD")) ||
		!strings.Contains(diag, "--base <file-path>") || strings.Contains(diag, "8273146") {
		t.Fatalf("Git baseline parser disagreement: stdout=%s stderr=%s", out, diag)
	}

	basePath := filepath.Join(dir, "openapi", "base.yaml")
	write(t, basePath, divergent)
	out, diag = runCLI(t, dir, 2, "diff", "--base", basePath, "--format", "json")
	if out != "" || !strings.Contains(diag, "could not compare captured Contracts") ||
		strings.Contains(diag, "--base <file-path>") || strings.Contains(diag, "8273146") {
		t.Fatalf("file baseline parser disagreement: stdout=%s stderr=%s", out, diag)
	}
}

func TestDiffBreakingAndFileBaseline(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	testgit.Init(t, dir)
	testgit.Run(t, dir, "add", "openapi")
	testgit.Run(t, dir, "commit", "-qm", "Commit original Contract")
	path := filepath.Join(dir, "openapi", "api.yaml")
	original := read(t, path)
	basePath := filepath.Join(dir, "openapi", "base.yaml")
	write(t, basePath, original)
	before, remainder, _ := strings.Cut(original, "  /status:\n")
	_, after, _ := strings.Cut(remainder, "components:\n")
	write(t, path, before+"components:\n"+after)
	args := []string{"diff", "--base", "openapi/base.yaml", "--format", "json"}
	report := struct {
		Base                         string
		BreakingCount, ConflictCount int
	}{}
	out, diag := runCLI(t, dir, 1, append(args, "--fail-on-breaking")...)
	decode(t, out, &report)
	if diag != "" || !strings.HasSuffix(filepath.ToSlash(report.Base), "/openapi/base.yaml") ||
		report.BreakingCount == 0 || report.ConflictCount != 0 {
		t.Fatalf("breaking-only diff stdout=%s stderr=%s", out, diag)
	}
	same, diag := runCLI(t, dir, 0, append(args, "--fail-on-conflict")...)
	if out != same || diag != "" {
		t.Fatalf("conflict-only diff stdout=%s stderr=%s", same, diag)
	}
	out, diag = runCLI(t, dir, 0, "diff", "--format", "text")
	if !strings.Contains(out, "breaking change(s)") || !strings.Contains(out, "Operation removed without deprecation") || diag != "" {
		t.Fatalf("text diff stdout=%s stderr=%s", out, diag)
	}
}

func TestInitPreservesExistingFiles(t *testing.T) {
	dir := copyFlightContract(t)
	configDir := filepath.Join(dir, ".specmoor")
	ignorePath := filepath.Join(configDir, ".gitignore")
	rulePath := filepath.Join(configDir, "rules", "existing.yaml")
	write(t, ignorePath, "# user content\n*.bak")
	write(t, rulePath, "existing Rule content")
	for _, flags := range [][]string{nil, {"--force"}} {
		runCLI(t, dir, 0, append([]string{"init", "--contract", "openapi/api.yaml"}, flags...)...)
		if read(t, ignorePath) != "# user content\n*.bak\n.local/\n" || read(t, rulePath) != "existing Rule content" {
			t.Fatal("init failed to preserve existing configuration files")
		}
	}

	// A reference file can have the same basename and extension as the starter.
	relative := filepath.Join("other", "service.yaml")
	contractPath := filepath.Join(dir, "openapi", "api.yaml")
	write(t, contractPath, strings.ReplaceAll(read(t, contractPath), "./schemas.json", "../other/service.yaml"))
	schema := read(t, filepath.Join(dir, "openapi", "schemas.json"))
	write(t, filepath.Join(dir, relative), schema)
	for _, destination := range []string{"other", "linked"} {
		if destination == "linked" {
			if err := os.Mkdir(filepath.Join(dir, destination), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", relative), filepath.Join(dir, destination, "service.yaml")); err != nil {
				t.Logf("Skipping symlink alias check: %v", err)
				continue
			}
		}
		out, diag := runCLI(t, dir, 2, "init", "--contract", "openapi/api.yaml", "--config", destination, "--force")
		if out != "" || !strings.Contains(diag, "Contract source") || read(t, filepath.Join(dir, relative)) != schema {
			t.Fatalf("init aliased Contract stdout=%s stderr=%s", out, diag)
		}
	}
}

func TestRuleActivationReports(t *testing.T) {
	dir := copyFlightContract(t)
	installFlightRules(t, dir)
	api := filepath.Join(dir, "openapi", "api.yaml")
	base := filepath.Join(dir, "openapi", "baseline.yaml")
	write(t, base, read(t, api))
	write(t, api, strings.Replace(read(t, api), "operationId: getStatus", "operationId: newStatus", 1))
	rulePath := filepath.Join(dir, ".specmoor", "rules", "draft.yaml")
	const draft = "version: 1\nrules: [{id: draft, enabled: false, operationId: getStatus, response: {status: 200}}]\n"
	write(t, rulePath, draft)
	server := startCLI(t, dir, "--watch=false", "--port", "0")
	startup := server.event(t, "startup-diagnostics")
	if startup.Reconciliation == nil || len(startup.Reconciliation.OrphanedRules) != 1 || startup.Reconciliation.ConflictCount != 0 {
		t.Fatalf("startup diagnostics = %+v", startup)
	}
	server.event(t, "listener-ready")
	server.stop(t)
	for _, enabled := range []bool{false, true} {
		wantCode, severity := 0, "advisory"
		if enabled {
			write(t, rulePath, strings.Replace(draft, "false", "true", 1))
			wantCode, severity = 1, "conflict"
		}
		for _, args := range [][]string{{"validate"}, {"diff", "--base", base, "--fail-on-conflict"}} {
			out, _ := runCLI(t, dir, wantCode, args...)
			if !strings.Contains(out, severity) || !strings.Contains(out, "draft") || !strings.Contains(out, fmt.Sprintf("enabled=%t", enabled)) {
				t.Fatalf("text report: %s", out)
			}
			out, _ = runCLI(t, dir, wantCode, append(args, "--format", "json")...)
			type result struct {
				ConflictCount int
				OrphanedRules []struct {
					RuleID, Severity          string
					Enabled                   *bool
					SuggestedOperationAnchors []string
				}
			}
			var report struct {
				result
				Passed         bool
				Reconciliation result
				Changes        []json.RawMessage
				ImpactedRules  []struct {
					RuleID        string
					Enabled       *bool
					ChangeIndexes []int
				}
			}
			decode(t, out, &report)
			got := report.result
			if args[0] == "diff" {
				got = report.Reconciliation
				if len(report.Changes) != 1 || len(report.ImpactedRules) != 1 {
					t.Fatalf("diff changes and impacts: %s", out)
				}
				impact := report.ImpactedRules[0]
				if impact.Enabled == nil || *impact.Enabled != enabled || impact.RuleID != "draft" || !slices.Equal(impact.ChangeIndexes, []int{0}) {
					t.Fatalf("diff impacts: %s", out)
				}
				if len(got.OrphanedRules) != 1 || !slices.Equal(got.OrphanedRules[0].SuggestedOperationAnchors, []string{"newStatus"}) {
					t.Fatalf("diff suggestions: %s", out)
				}
			} else if report.Passed == enabled {
				t.Fatalf("validate pass state: %s", out)
			}
			if got.ConflictCount != wantCode || len(got.OrphanedRules) != 1 {
				t.Fatalf("conflicts and orphans: %s", out)
			}
			orphan := got.OrphanedRules[0]
			if orphan.Enabled == nil || *orphan.Enabled != enabled || orphan.Severity != severity || orphan.RuleID != "draft" {
				t.Fatalf("orphan: %s", out)
			}
		}
	}
}
