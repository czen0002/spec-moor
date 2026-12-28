package application_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
)

const scaffoldContract = `openapi: 3.1.0
info: {title: Samples, version: '1'}
paths:
  /sample:
    get:
      operationId: sample
      responses:
        '200': {description: large, content: {application/vnd.test+json: {example: [9007199254740993]}}}
        '201': {description: nullable, content: {application/json: {schema: {type: 'null'}, example: null}}}
        '202': {description: text, content: {text/plain: {example: "123"}}}
        '203': {description: binary, content: {application/octet-stream: {example: "\0\x01"}}}
        '204': {description: empty}
        '4XX': {description: required, headers: {X-Required: {required: true, schema: {type: string}}}}
`

func scaffoldService(t *testing.T, contract string) string {
	t.Helper()
	dir := t.TempDir()
	writeGenerationFile(t, dir, "contract.yaml", contract)
	if err := config.WriteStarter(dir, "contract.yaml", "Samples", false); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestScaffoldResponse(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		status                     int
		id, media, body, extension string
	}{
		{"JSON", 0, "sample-200", "application/vnd.test+json", "[9007199254740993]", ".json"},
		{"null", 201, "sample-201", "application/json", "null", ".json"},
		{"text", 202, "sample-202", "text/plain", "123", ".txt"},
		{"binary", 203, "sample-203", "application/octet-stream", "\x00\x01", ".bin"},
		{"empty", 204, "sample-204", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, paired := range []bool{false, true} {
				dir := scaffoldService(t, scaffoldContract)
				got, err := application.ScaffoldRule(application.Input{ConfigDir: dir}, application.GenerationOptions{Anchor: "GET /sample", Status: tc.status}, paired)
				if paired && tc.extension == "" || !paired && tc.extension == ".bin" {
					if err == nil {
						t.Fatal("unsupported body accepted")
					}
					assertNoStarter(t, dir)
					continue
				}
				want := []string{"rules/" + tc.id + ".yaml"}
				if paired {
					want = append([]string{"fixtures/" + tc.id + tc.extension}, want...)
				}
				if err != nil || got.RuleID != tc.id || !slices.Equal(got.Paths, want) {
					t.Fatalf("got %+v, %v", got, err)
				}
				defs, err := config.LoadRules(dir)
				if err != nil || len(defs) != 1 || defs[0].Enabled ||
					defs[0].OperationID != "sample" || defs[0].Path != "" {
					t.Fatalf("reloaded %+v, %v", defs, err)
				}
				r := defs[0].Response
				if r.Headers["Content-Type"] != tc.media {
					t.Fatal(r)
				}
				switch {
				case paired:
					data, err := os.ReadFile(filepath.Join(dir, want[0]))
					if err != nil || string(data) != tc.body || r.Fixture != tc.id+tc.extension || r.Body != nil {
						t.Fatalf("Fixture %q: %+v, %v", data, r, err)
					}
				case tc.extension == "":
					if r.Body != nil || r.Fixture != "" || len(r.Headers) != 0 {
						t.Fatal(r)
					}
				case tc.extension == ".txt":
					if r.Body == nil || r.Body.Text == nil || *r.Body.Text != tc.body {
						t.Fatal(r)
					}
				default:
					if r.Body == nil || string(r.Body.JSON) != tc.body {
						t.Fatal(r)
					}
				}
			}
		})
	}
}

func assertNoStarter(t *testing.T, dir string) {
	t.Helper()
	for _, sub := range []string{"rules", "fixtures"} {
		files, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil || len(files) != 0 {
			t.Fatalf("%s: %v, %v", sub, files, err)
		}
	}
}

func TestScaffoldRefusals(t *testing.T) {
	dir := scaffoldService(t, scaffoldContract)
	for _, input := range []application.Input{{ConfigDir: dir}, {ContractPath: filepath.Join(dir, "contract.yaml")}} {
		for _, status := range []int{204, 404} {
			opts := application.GenerationOptions{Anchor: "sample", Status: status}
			if _, err := application.GenerateFixture(input, opts); err == nil {
				t.Fatal("created invalid Fixture")
			}
			if _, err := application.ScaffoldRule(input, opts, true); err == nil {
				t.Fatal("created invalid Rule")
			}
		}
	}
	opts := application.GenerationOptions{Anchor: "sample"}
	standalone := application.Input{ContractPath: filepath.Join(dir, "contract.yaml")}
	if _, err := application.GenerateFixture(standalone, opts); err == nil {
		t.Fatal("created standalone Fixture")
	}
	if _, err := application.ScaffoldRule(standalone, opts, false); err == nil {
		t.Fatal("created standalone Rule")
	}
	assertNoStarter(t, dir)
}

func TestScaffoldNames(t *testing.T) {
	for _, tc := range []struct{ anchor, stem string }{{"../../getHTTPItem", "get-http-item"}, {"⭐", "operation"}, {"fetch_member.info", "fetch-member-info"}} {
		dir := scaffoldService(t, strings.Replace(scaffoldContract, "operationId: sample", "operationId: '"+tc.anchor+"'", 1))
		got, err := application.ScaffoldRule(application.Input{ConfigDir: dir}, application.GenerationOptions{Anchor: tc.anchor}, false)
		if err != nil || got.RuleID != tc.stem+"-200" || !slices.Equal(got.Paths, []string{"rules/" + tc.stem + "-200.yaml"}) {
			t.Fatalf("anchor %q: %+v %v", tc.anchor, got, err)
		}
	}
}

func TestScaffoldCollisions(t *testing.T) {
	for _, tc := range []struct {
		name, id, ref string
		allow         bool
	}{
		{"duplicate", "sample-200", "other.json", false},
		{"direct", "other", "sample-200.json", false},
		{"alias", "other", "./SAMPLE-200.json", false},
		{"link", "other", "link.json", false},
		{"unrelated", "other", "unrelated.json", true},
		{"disabled", "other", "sample-200.json", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := scaffoldService(t, scaffoldContract)
			if tc.name == "link" {
				if err := os.Symlink("sample-200.json", filepath.Join(dir, "fixtures/link.json")); err != nil {
					t.Skip(err)
				}
			}
			enabled := "true"
			if tc.name == "disabled" {
				enabled = "false"
			}
			existing := "version: 1\nrules: [{id: " + tc.id + ", enabled: " + enabled + ", operationId: sample, response: {status: 200, fixture: " + tc.ref + "}}]"
			writeGenerationFile(t, dir, "rules/other.yaml", existing)
			_, err := application.ScaffoldRule(application.Input{ConfigDir: dir}, application.GenerationOptions{Anchor: "sample"}, true)
			if (err == nil) != tc.allow {
				t.Fatalf("allow=%v: %v", tc.allow, err)
			}
			if !tc.allow {
				for _, path := range []string{"fixtures/sample-200.json", "rules/sample-200.yaml"} {
					if _, err := os.Lstat(filepath.Join(dir, path)); !os.IsNotExist(err) {
						t.Fatal("unexpected file", path)
					}
				}
			}
		})
	}
}

func TestScaffoldLossyNumber(t *testing.T) {
	const literal = "18446744073709551617001"
	dir := scaffoldService(t, strings.Replace(scaffoldContract, "9007199254740993", literal, 1))
	input := application.Input{ConfigDir: dir}
	opts := application.GenerationOptions{Anchor: "sample", Source: "example"}
	generated, err := application.Generate(input, opts)
	if err != nil || string(generated.Body) != "["+literal+"]" {
		t.Fatalf("expected exact input, got %s, %v", generated.Body, err)
	}
	if _, err := application.ScaffoldRule(input, opts, false); err == nil {
		t.Fatal("published a rounded inline number")
	}
	assertNoStarter(t, dir)
}

func TestScaffoldStartDir(t *testing.T) {
	for _, paired := range []bool{false, true} {
		dir := scaffoldService(t, scaffoldContract)
		opts := application.GenerationOptions{Anchor: "sample"}
		create := func(path string) (application.Created, error) {
			input := application.Input{StartDir: dir, ConfigDir: path}
			if paired {
				return application.ScaffoldRule(input, opts, true)
			}
			return application.GenerateFixture(input, opts)
		}
		missing := filepath.FromSlash("missing/..")
		if _, err := os.Stat(dir + string(filepath.Separator) + missing); os.IsNotExist(err) {
			if _, err := create(missing); err == nil {
				t.Error("missing intermediate path accepted")
			}
			assertNoStarter(t, dir)
		}
		created, err := create(filepath.FromSlash("rules/.."))
		if err != nil || len(created.Paths) == 0 {
			t.Fatalf("valid selector relative to StartDir: %+v, %v", created, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "fixtures/sample-200.json"))
		if err != nil || string(data) != "[9007199254740993]" {
			t.Fatalf("wrong Service: %q, %v", data, err)
		}
	}
}
