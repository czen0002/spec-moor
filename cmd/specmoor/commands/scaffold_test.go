package commands_test

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
)

func checkStageNotices(t *testing.T, service, diag string, finals ...string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		if diag != "" {
			t.Fatalf("unexpected diagnostic %q", diag)
		}
		return
	}
	lines := strings.Split(strings.TrimSuffix(diag, "\n"), "\n")
	if len(lines) != len(finals) {
		t.Fatalf("expected one stage notice per file, got %q", diag)
	}
	for i, final := range finals {
		path, ok := strings.CutPrefix(lines[i], "retained private staging copy ")
		if !ok || filepath.Dir(path) != ".local" || !strings.HasPrefix(path, ".local/.#specmoor-"+filepath.Dir(final)+"-") || !strings.HasSuffix(path, ".tmp") {
			t.Fatalf("unexpected staging diagnostic %q", lines[i])
		}
		stage, target := filepath.Join(service, path), filepath.Join(service, final)
		a, err := os.Lstat(stage)
		b, statErr := os.Lstat(target)
		if err != nil || statErr != nil || !a.Mode().IsRegular() || a.Mode().Perm() != 0o600 || os.SameFile(a, b) || read(t, stage) != read(t, target) {
			t.Fatal("expected separate private staging copy with matching bytes", err, statErr)
		}
	}
}

func TestScaffoldMacOS(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("APFS staging")
	}
	for _, kind := range []string{"success", "symlink", "blocked", "mkdir denied"} {
		t.Run(kind, func(t *testing.T) {
			dir, outside := copyFlightContract(t), t.TempDir()
			runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
			service := filepath.Join(dir, ".specmoor")
			local := filepath.Join(service, ".local")
			code := 2
			switch kind {
			case "success":
				code = 0
			case "symlink":
				if err := os.Symlink(outside, local); err != nil {
					t.Fatal(err)
				}
			case "blocked":
				write(t, local, "preserve")
			case "mkdir denied":
				if os.Geteuid() == 0 {
					t.Skip("root bypasses directory write restrictions")
				}
				if err := os.Chmod(service, 0o500); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(service, 0o700)
			}
			out, diag := runCLI(t, dir, code, "rules", "init", "createBooking", "--with-fixture", "--format", "json")
			if code == 0 {
				if out != `{"ruleId":"create-booking-200","paths":["fixtures/create-booking-200.json","rules/create-booking-200.yaml"]}`+"\n" {
					t.Fatal(out)
				}
				checkStageNotices(t, service, diag, "fixtures/create-booking-200.json", "rules/create-booking-200.yaml")
				return
			}
			if out != "" || !strings.Contains(diag, ".local") || strings.Contains(diag, dir) || strings.Contains(diag, outside) {
				t.Fatal(out, diag)
			}
			for _, path := range []string{outside, filepath.Join(service, "fixtures"), filepath.Join(service, "rules")} {
				if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
					t.Fatal("unexpected files", entries, err)
				}
			}
			if kind == "blocked" && read(t, local) != "preserve" {
				t.Fatal("changed existing file")
			}
		})
	}
}

func TestScaffold(t *testing.T) {
	t.Run("paired", func(t *testing.T) {
		dir := copyFlightContract(t)
		runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
		out, diag := runCLI(t, dir, 0, "rules", "init", "createBooking", "--status", "200", "--with-fixture")
		data := read(t, filepath.Join(dir, ".specmoor/rules/create-booking-200.yaml"))
		if !strings.Contains(data, "enabled: false") || !strings.Contains(data, "create-booking-200.json") {
			t.Fatal(data)
		}
		checkStageNotices(t, filepath.Join(dir, ".specmoor"), diag, "fixtures/create-booking-200.json", "rules/create-booking-200.yaml")
		if !strings.Contains(out, "fixtures/create-booking-200.json") || !strings.Contains(out, "rules/create-booking-200.yaml") {
			t.Fatal(out, diag)
		}
		defs, err := config.LoadRules(filepath.Join(dir, ".specmoor"))
		if err != nil || len(defs) != 1 || defs[0].Enabled || defs[0].ID != "create-booking-200" ||
			defs[0].Response.Fixture != "create-booking-200.json" {
			t.Fatal(defs, err)
		}
		before := scaffoldTree(t, dir)
		for _, anchor := range []string{"createBooking", "POST /bookings"} {
			runCLI(t, dir, 2, "rules", "init", anchor, "--with-fixture")
		}
		if !maps.Equal(before, scaffoldTree(t, dir)) {
			t.Fatal("repeated command changed files")
		}
	})
	t.Run("inline and independent", func(t *testing.T) {
		dir := copyFlightContract(t)
		runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
		out, diag := runCLI(t, dir, 0, "--config", ".specmoor", "rules", "init", "GET /status", "--source", "example", "--format", "json")
		var report struct {
			RuleID string
			Paths  []string
		}
		decode(t, out, &report)
		checkStageNotices(t, filepath.Join(dir, ".specmoor"), diag, "rules/get-status-200.yaml")
		if report.RuleID != "get-status-200" || !slices.Equal(report.Paths, []string{"rules/get-status-200.yaml"}) {
			t.Fatal(out, diag)
		}
		defs, err := config.LoadRules(filepath.Join(dir, ".specmoor"))
		if err != nil || len(defs) != 1 || defs[0].Enabled ||
			defs[0].Response.Body == nil || string(defs[0].Response.Body.JSON) != `"example"` {
			t.Fatal(defs, err)
		}
		out, diag = runCLI(t, dir, 0, "fixtures", "generate", "getStatus", "--source", "example")
		checkStageNotices(t, filepath.Join(dir, ".specmoor"), diag, "fixtures/get-status-200.json")
		if !strings.Contains(out, "fixtures/get-status-200.json") ||
			read(t, filepath.Join(dir, ".specmoor/fixtures/get-status-200.json")) != `"example"` {
			t.Fatal(out, diag)
		}
	})
	t.Run("invalid flags", func(t *testing.T) {
		dir := copyFlightContract(t)
		runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
		before := scaffoldTree(t, dir)
		for _, cmd := range [][]string{{"rules", "init", "createBooking"}, {"fixtures", "generate", "createBooking"}} {
			for _, invalid := range [][]string{{"--contract", "openapi/api.yaml"}, {"--enabled"}, {"--import", "source"}, {"--force"},
				{"--overwrite"}, {"--source", "unknown"}, {"--format", "raw"}, {"--status", "199"}} {
				runCLI(t, dir, 2, append(cmd, invalid...)...)
			}
		}
		runCLI(t, dir, 2, "fixtures", "generate", "createBooking", "--with-fixture")
		runCLI(t, dir, 1, "rules", "init", "createBooking", "--source", "example")
		if !maps.Equal(before, scaffoldTree(t, dir)) {
			t.Fatal("invalid invocation wrote files")
		}
	})
	t.Run("generation failure and fallback", func(t *testing.T) {
		dir := copyFlightContract(t)
		path := filepath.Join(dir, "openapi/api.yaml")
		write(t, path, strings.NewReplacer("example: example", "example: private-value",
			"description: Booking status", "description: Booking status\n          headers: {X-Required: {required: true, schema: {type: string}}}").Replace(read(t, path)))
		runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
		before := scaffoldTree(t, dir)
		for _, args := range [][]string{{"rules", "init", "createBooking", "--with-fixture"}, {"fixtures", "generate", "createBooking"}} {
			out, diag := runCLI(t, dir, 1, args...)
			if out != "" || !strings.Contains(diag, "X-Required") {
				t.Fatal(out, diag)
			}
		}
		if !maps.Equal(before, scaffoldTree(t, dir)) {
			t.Fatal("failed generation wrote files")
		}
		out, diag := runCLI(t, dir, 0, "rules", "init", "getStatus", "--seed", "42", "--format", "json")
		if !json.Valid([]byte(out)) || !strings.Contains(diag, "warning") || strings.Contains(out+diag, "private-value") {
			t.Fatal(out, diag)
		}
	})
	t.Run("existing destination and escaping link", func(t *testing.T) {
		dir := copyFlightContract(t)
		runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
		write(t, filepath.Join(dir, ".specmoor/rules/create-booking-200.yaml"), "version: 1\nrules: []\n")
		before := scaffoldTree(t, dir)
		runCLI(t, dir, 2, "rules", "init", "createBooking", "--with-fixture")
		if !maps.Equal(before, scaffoldTree(t, dir)) {
			t.Fatal("collision left files")
		}
		outside := filepath.Join(dir, "outside")
		write(t, outside, "preserve")
		if err := os.Symlink(outside, filepath.Join(dir, ".specmoor/fixtures/get-status-200.json")); err != nil {
			t.Skip(err)
		}
		runCLI(t, dir, 2, "rules", "init", "getStatus", "--with-fixture")
		if read(t, outside) != "preserve" {
			t.Fatal("overwrote outside file")
		}
	})
}

func scaffoldTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			tree[path] = ""
		} else {
			tree[path] = read(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

const journeyBody = `{"flight":"journey-body-sentinel"}`
const journeyKey = "journey-secret-key"

func checkJourneyPrivacy(t *testing.T, s string) {
	t.Helper()
	if strings.Contains(s, "journey-body-sentinel") || strings.Contains(s, journeyKey) {
		t.Fatal("request data leaked")
	}
}

func TestScaffoldJourneyIsolation(t *testing.T) {
	dir := copyFlightContract(t)
	commands := [][]string{
		{"operations"}, {"inspect", "createBooking"},
		{"validate-request", "POST", "/bookings", "--query", "api_key=" + journeyKey, "--header", "Content-Type: application/json", "--body", journeyBody},
		{"validate-response", "createBooking", "--status", "200", "--header", "Content-Type: application/json", "--body", `{"status":"confirmed"}`},
		{"generate", "createBooking"}, {"simulate", "POST", "/bookings", "--query", "api_key=" + journeyKey, "--header", "Content-Type: application/json", "--body", journeyBody},
	}
	service := filepath.Join(dir, ".specmoor/service.yaml")
	write(t, service, "[")
	for _, invalid := range []bool{true, false} {
		if !invalid {
			if err := os.RemoveAll(filepath.Dir(service)); err != nil {
				t.Fatal(err)
			}
		}
		before := scaffoldTree(t, dir)
		for _, args := range commands {
			standalone := append(args, "--contract", "openapi/api.yaml")
			if invalid {
				runCLI(t, dir, 2, args...)
			}
			for _, format := range [][]string{nil, {"--format", "json"}} {
				out, diag := runCLI(t, dir, 0, append(standalone, format...)...)
				if out == "" || diag != "" || strings.Contains(out, "ruleCount") ||
					len(format) > 0 && !json.Valid([]byte(out)) {
					t.Fatal(out, diag)
				}
				checkJourneyPrivacy(t, out+diag)
			}
			_, diag := runCLI(t, dir, 2, append(standalone, "--config", ".specmoor")...)
			checkJourneyPrivacy(t, diag)
		}
		if !maps.Equal(before, scaffoldTree(t, dir)) {
			t.Fatal("standalone command changed files")
		}
	}
	runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
	write(t, filepath.Join(dir, ".specmoor/rules/broken.yaml"), "[")
	for _, args := range commands[:2] {
		out, diag := runCLI(t, dir, 0, args...)
		if !strings.Contains(out, "unavailable") || diag == "" {
			t.Fatal(out, diag)
		}
		out, diag = runCLI(t, dir, 0, append(args, "--format", "json")...)
		if !strings.Contains(out, `"ruleCount":null`) || diag == "" {
			t.Fatal(out, diag)
		}
	}
	for _, args := range commands[2:5] {
		runCLI(t, dir, 0, args...)
	}
	for _, args := range [][]string{commands[5], {"rules", "list"}, {"rules", "inspect", "draft"}, {"rules", "init", "createBooking"}} {
		out, diag := runCLI(t, dir, 2, args...)
		if out != "" || diag == "" {
			t.Fatal(out, diag)
		}
		checkJourneyPrivacy(t, diag)
	}
	out, diag := runCLI(t, dir, 0, "fixtures", "generate", "createBooking", "--format", "json", "--seed", "42", "--source", "schema")
	checkStageNotices(t, filepath.Join(dir, ".specmoor"), diag, "fixtures/create-booking-200.json")
	if strings.TrimSpace(out) != `{"paths":["fixtures/create-booking-200.json"]}` {
		t.Fatal(out, diag)
	}
}

func TestScaffoldJourney(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := copyFlightContract(t)
			api := filepath.Join(dir, "openapi/api.yaml")
			anchor, id := "createBooking", "create-booking-200"
			if version == "3.1.0" {
				write(t, api, strings.NewReplacer("3.0.3", version, "      operationId: createBooking\n", "").Replace(read(t, api)))
				anchor, id = "POST /bookings", "post-bookings-200"
			}
			sources := scaffoldTree(t, filepath.Dir(api))
			runCLI(t, dir, 0, "init", "--contract", "openapi/api.yaml")
			cfg := filepath.Join(dir, ".specmoor/service.yaml")
			write(t, cfg, read(t, cfg)+"generation: {seed: 42}\n")
			server := startCLI(t, dir, "--watch", "--port", "0")
			address := server.event(t, "listener-ready").Address
			out, diag := runCLI(t, dir, 0, "rules", "init", anchor, "--with-fixture", "--format", "json")
			var created struct {
				RuleID string
				Paths  []string
			}
			decode(t, out, &created)
			checkStageNotices(t, filepath.Join(dir, ".specmoor"), diag, "fixtures/"+id+".json", "rules/"+id+".yaml")
			if created.RuleID != id || !slices.Equal(created.Paths, []string{"fixtures/" + id + ".json", "rules/" + id + ".yaml"}) {
				t.Fatal(out, diag)
			}
			server.event(t, "reload-accepted")
			rule := filepath.Join(dir, ".specmoor", created.Paths[1])
			fixture := filepath.Join(dir, ".specmoor", created.Paths[0])
			draft := strings.Replace(read(t, rule), "priority: 0", "priority: 7", 1)
			write(t, rule, draft)
			const edited = `{"status":"waitlisted","note":"edited"}`
			write(t, fixture, edited)
			server.event(t, "reload-accepted")
			for _, args := range [][]string{{"rules", "list"}, {"rules", "inspect", id}} {
				for _, format := range [][]string{nil, {"--format", "json"}} {
					out, diag := runCLI(t, dir, 0, append(args, format...)...)
					if !strings.Contains(out, id) || diag != "" ||
						len(format) > 0 && (!json.Valid([]byte(out)) || !strings.Contains(out, `"priority":7`)) {
						t.Fatal(out, diag)
					}
				}
			}
			before, _ := runCLI(t, dir, 0, "logs", "--format", "json")
			out, diag = runCLI(t, dir, 0, "simulate", "POST", "/bookings", "--query", "api_key="+journeyKey,
				"--header", "Content-Type: application/json", "--body", journeyBody, "--enable-rule", id, "--format", "json")
			after, _ := runCLI(t, dir, 0, "logs", "--format", "json")
			checkJourneyPrivacy(t, out+diag)
			var preview simulatedResponse
			decode(t, out, &preview)
			if before != after || read(t, rule) != draft || preview.OperationAnchor != anchor ||
				preview.EnabledRuleID != id || preview.RuleID != id || preview.Source != "rule" || preview.Status != 200 ||
				preview.InboundOutcome != "passed" || preview.OutboundOutcome != "passed" {
				t.Fatal(out, diag, before, after)
			}
			assertSameJSON(t, []byte(edited), preview.Body)
			path := "/bookings?api_key=" + journeyKey
			fallback, _ := request(t, "POST", address, path, journeyBody, 200)
			generated, _ := runCLI(t, dir, 0, "generate", anchor)
			assertSameJSON(t, []byte(generated), []byte(fallback))
			write(t, rule, strings.Replace(draft, "enabled: false", "enabled: true", 1))
			server.event(t, "reload-accepted")
			live, media := request(t, "POST", address, path, journeyBody, preview.Status)
			assertSameJSON(t, preview.Body, []byte(live))
			if media != preview.Headers.Get("Content-Type") {
				t.Fatal(media)
			}
			waitForHistory(t, dir, 2)
			out, diag = runCLI(t, dir, 0, "logs", "--format", "json")
			checkJourneyPrivacy(t, out+diag)
			var log struct {
				Entries []struct {
					ResponseSource, MatchedRuleID, ValidationStatus, InboundValidationMode, OutboundValidationMode string
					StatusCode                                                                                     int
					Violations                                                                                     []json.RawMessage
				}
			}
			decode(t, out, &log)
			if len(log.Entries) != 2 || log.Entries[1].ResponseSource != "generated" {
				t.Fatal(out)
			}
			row := log.Entries[0]
			if row.MatchedRuleID != id || row.ResponseSource != preview.Source || row.StatusCode != preview.Status ||
				row.ValidationStatus != preview.InboundOutcome || row.ValidationStatus != preview.OutboundOutcome ||
				row.InboundValidationMode != preview.InboundMode || row.OutboundValidationMode != preview.OutboundMode || len(row.Violations) != 0 {
				t.Fatal(out)
			}
			write(t, rule, draft)
			server.event(t, "reload-accepted")
			if err := os.Remove(fixture); err != nil {
				t.Fatal(err)
			}
			event := server.event(t, "reload-accepted")
			if event.Reconciliation == nil || len(event.Reconciliation.Violations) != 1 ||
				event.Reconciliation.Violations[0].Code != "missing-fixture" || event.Reconciliation.Violations[0].Severity != "advisory" {
				t.Fatal(event)
			}
			runCLI(t, dir, 0, "fixtures", "generate", anchor)
			event = server.event(t, "reload-accepted")
			if event.Reconciliation != nil && len(event.Reconciliation.Violations) > 0 {
				t.Fatal(event)
			}
			runCLI(t, dir, 0, "validate")
			server.stop(t)
			if runtime.GOOS != "windows" {
				checkJourneyPrivacy(t, server.stderr.String())
				if strings.Contains(server.stderr.String(), "reload-rejected") {
					t.Fatal("incomplete reload")
				}
			}
			if !maps.Equal(sources, scaffoldTree(t, filepath.Dir(api))) {
				t.Fatal("Contract changed")
			}
		})
	}
}

func TestScaffoldConfigSelector(t *testing.T) {
	for _, cmd := range [][]string{{"rules", "init", "createBooking", "--with-fixture"}, {"fixtures", "generate", "createBooking"}} {
		for _, component := range []string{"link", "missing", "openapi"} {
			t.Run(cmd[0]+"/"+component+"/relative", func(t *testing.T) {
				checkScaffoldSelector(t, cmd, component, false)
			})
			t.Run(cmd[0]+"/"+component+"/absolute", func(t *testing.T) {
				checkScaffoldSelector(t, cmd, component, true)
			})
		}
	}
}

func checkScaffoldSelector(t *testing.T, cmd []string, component string, absolute bool) {
	t.Helper()
	dir, other := copyFlightContract(t), copyFlightContract(t)
	for _, base := range []string{dir, other} {
		runCLI(t, base, 0, "init", "--contract", "openapi/api.yaml")
	}
	if component == "link" {
		if err := os.Symlink(filepath.Join(other, "openapi"), filepath.Join(dir, component)); err != nil {
			t.Skip(err)
		}
	}
	// Keep the actual traversal intact. Join would erase the case under test.
	selector := filepath.FromSlash(component + "/../.specmoor")
	full := dir + string(filepath.Separator) + selector
	if absolute {
		selector = full
	}
	local, remote := filepath.Join(dir, ".specmoor"), filepath.Join(other, ".specmoor")
	before, elsewhere := scaffoldTree(t, local), scaffoldTree(t, remote)
	// Windows can collapse ".." before following the link or checking
	// whether a component exists. Exercise that native spelling too.
	valid := component == "openapi"
	if runtime.GOOS == "windows" {
		got, err := os.Stat(full)
		expected, statErr := os.Stat(local)
		valid = err == nil && statErr == nil && os.SameFile(got, expected)
	}
	code := 2
	if valid {
		code = 0
	}
	out, diag := runCLI(t, dir, code, append(cmd, "--config", selector)...)
	if !maps.Equal(elsewhere, scaffoldTree(t, remote)) {
		t.Fatal("changed a different Service")
	}
	if valid {
		paths := []string{"fixtures/create-booking-200.json"}
		if cmd[0] == "rules" {
			paths = append(paths, "rules/create-booking-200.yaml")
		}
		checkStageNotices(t, local, diag, paths...)
		if !strings.Contains(out, "fixtures/create-booking-200.json") || maps.Equal(before, scaffoldTree(t, local)) {
			t.Fatal(out, diag)
		}
	} else if out != "" || diag == "" || !maps.Equal(before, scaffoldTree(t, local)) {
		t.Fatalf("invalid selector changed the cleaned Service, stdout=%q stderr=%q", out, diag)
	}
}
