package rules_test

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/rules"
)

func TestRuleMatchingRanksNormalizedPredicatesAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "z.yaml", `version: 1
rules:
  - id: high-priority
    enabled: true
    operationId: readMember
    priority: 2
    match: {query: {promote: {exists: true}}}
    response: {status: 200}
  - id: lexical-loser
    enabled: true
    operationId: readMember
    match: {path: {id: {exact: 'a/b'}}, query: {tag: {regex: '^vip$'}}}
    response: {status: 200}
`)
	writeRuleFile(t, dir, "a.yaml", `version: 1
rules:
  - id: fallback
    enabled: true
    operationId: readMember
    response: {status: 200}
  - id: lexical-winner
    enabled: true
    method: get
    path: /members/{id}
    match: {path: {id: {exact: 'a/b'}}, query: {tag: {regex: '^vip$'}}}
    response: {status: 200}
  - id: declaration-loser
    enabled: true
    operationId: readMember
    match: {query: {tag: {regex: '^vip$'}}, path: {id: {exact: 'a/b'}}}
    response: {status: 200}
  - id: normalized-header
    enabled: true
    operationId: readMember
    match:
      headers: {X-Tier: {exact: VIP}, x-tier: {exact: VIP}}
    response: {status: 200}
  - id: same-header
    enabled: true
    operationId: readMember
    match: {headers: {x-TIER: {exact: VIP}}}
    response: {status: 200}
  - id: different-priority
    enabled: true
    operationId: readMember
    priority: -1
    match: {headers: {x-tier: {exact: VIP}}}
    response: {status: 200}
  - id: different-operation
    enabled: true
    operationId: updateMember
    match: {query: {tag: {regex: '^vip$'}}, path: {id: {exact: 'a/b'}}}
    response: {status: 200}
  - id: orphaned
    enabled: true
    operationId: missing
    priority: 100
    response: {status: 200}
`)
	c := memberContract(t)
	engine, err := rules.Load(dir, c)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		url    string
		method string
		want   string
	}{
		{"/members/a%2Fb?tag=ordinary&tag=vip", http.MethodGet, "lexical-winner"},
		{"/members/a%2Fb?tag=ordinary&tag=vip&promote", http.MethodGet, "high-priority"},
		{"/members/no?tag=vip", http.MethodGet, "normalized-header"},
		{"/members/a%2Fb?tag=vip", http.MethodPost, "different-operation"},
	} {
		request := httptest.NewRequest(test.method, test.url, nil)
		request.Header["x-TiEr"] = []string{"ordinary", "VIP"}
		match := c.MatchRequest(request.Method, request.URL.EscapedPath())
		selected := engine.Match(match, rules.NewRequest(request, nil))
		if selected == nil || selected.ID() != test.want {
			t.Errorf("%s %s matched %v, want %q", test.method, test.url, selected, test.want)
		}
	}
	loaded := engine.Rules()
	index := slices.IndexFunc(loaded, func(rule *rules.Rule) bool { return rule.ID() == "orphaned" })
	if index < 0 {
		t.Fatal("Orphaned Rule was discarded")
	}
	orphan := loaded[index]
	if _, bound := orphan.Operation(); orphan.ConfiguredAnchor() != "missing" || bound {
		t.Fatalf("unresolved Rule = %v, bound = %v", orphan, bound)
	}
	warnings := engine.Warnings()
	if len(warnings) != 3 || !strings.Contains(warnings[0], "lexical-winner") ||
		!strings.Contains(warnings[0], "declaration-loser") || !strings.Contains(warnings[1], "normalized-header") ||
		!strings.Contains(warnings[1], "same-header") || !strings.Contains(warnings[2], "lexical-loser") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func memberContract(t *testing.T) *contract.Contract {
	t.Helper()
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{
		{ID: "readMember", Method: http.MethodGet, Path: "/members/{id}"},
		{ID: "updateMember", Method: http.MethodPost, Path: "/members/{id}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeRuleFile(t *testing.T, dir, name, content string) {
	t.Helper()
	rules := filepath.Join(dir, "rules")
	if err := os.MkdirAll(rules, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rules, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRuleJSONBodyPredicates(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "body.yaml", `version: 1
rules:
  - id: scalars
    enabled: true
    operationId: readMember
    match:
      body:
        - {path: '$.tier', exact: 'VIP😀'}
        - {path: '$.items[*]', regex: '^(true|false)$'}
        - {path: '$.number', exact: '9223372036854775811'}
        - {path: '$.exponent', exact: '1e500'}
        - {path: '$.nil', exact: 'null'}
        - {path: '$.nil', exists: true}
        - {path: '$.missing', exists: false}
    response: {status: 200}
  - id: root-string
    enabled: true
    operationId: readMember
    match: {body: [{path: '$', exact: 'value'}]}
    response: {status: 200}
  - id: absent
    enabled: true
    operationId: readMember
    match: {body: [{path: '$.missing', exists: false}]}
    response: {status: 200}
  - id: fallback
    enabled: true
    operationId: readMember
    response: {status: 200}
`)
	c := memberContract(t)
	engine, err := rules.Load(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		body string
		want string
	}{
		{`{"tier":"VIP\uD83D\uDE00","items":[{},false],"number":9223372036854775811,"exponent":1e500,"nil":null}`, "scalars"},
		{`{"tier":"VIP😀","items":[{},["false"]],"number":9223372036854775811,"exponent":1e500,"nil":null}`, "absent"},
		{`{"tier":"VIP😀","items":[false],"number":9223372036854775812,"exponent":1e500,"nil":null}`, "absent"},
		{`{"missing":null}`, "fallback"},
		{`{"different":null}`, "absent"},
		{`"value"`, "root-string"},
		{`null`, "absent"},
		{`{}`, "absent"},
		{`{broken`, "fallback"},
		{`{} {}`, "fallback"},
		{"  ", "fallback"},
		{"", "fallback"},
	} {
		request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
		match := c.MatchRequest(request.Method, request.URL.EscapedPath())
		got := engine.Match(match, rules.NewRequest(request, []byte(test.body)))
		if got == nil || got.ID() != test.want {
			t.Errorf("body %q matched %v, want %q", test.body, got, test.want)
		}
	}
}

func TestRuleRendersInlineTemplateAndEmptyBodies(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "responses.yaml", `version: 1
rules:
  - id: json-string
    enabled: true
    operationId: readMember
    match: {query: {json: {exists: true}}}
    response: {status: 200, headers: {x-Source: inline}, body: 'a"b'}
  - id: json-value
    enabled: true
    operationId: readMember
    match: {query: {object: {exists: true}}}
    response: {status: 200, body: {x: [1, true, null]}}
  - id: text
    enabled: true
    operationId: readMember
    match: {query: {text: {exists: true}}}
    response: {status: 200, body: 'a"b'}
  - id: template
    enabled: true
    operationId: readMember
    match: {query: {echo: {exists: true}}}
    response:
      status: 200
      template: |
        {"method":{{toJson .Request.Method}}, "path":{{toJson .Request.Path}}, "echo":"{{jsonEscape (.Request.Query "echo")}}", "query":{{toJson (.Request.QueryAll "echo")}}, "header":{{toJson (.Request.Header "x-tier")}}, "headers":{{toJson (.Request.Headers "X-Tier")}}, "body":{{toJson .Request.Body}}}
  - id: empty
    enabled: true
    operationId: readMember
    response: {status: 200, headers: {Content-Type: application/json, X-Source: empty}}
`)
	c := memberContract(t)
	engine, err := rules.Load(dir, c)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		id, url, media, body, want string
	}{
		{"json-string", "/members/1?json", "application/vnd.members+json; charset=utf-8", "", `"a\"b"`},
		{"json-value", "/members/1?object", "application/json", "", `{"x":[1,true,null]}`},
		{"text", "/members/1?text", "text/plain", "", `a"b`},
		{"template", "/members/a%2Fb?echo=%22%5C%0A&echo=copy", "application/json", `{"id":9223372036854775811}`,
			`{"method":"GET", "path":"/members/a/b", "echo":"\"\\\n", "query":["\"\\\n","copy"], "header":"first", "headers":["first","second"], "body":{"id":9223372036854775811}}` + "\n"},
		{"empty", "/members/1", "", "", ""},
	} {
		t.Run(test.id, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.url, nil)
			request.Header.Add("X-Tier", "first")
			request.Header.Add("X-Tier", "second")
			input := rules.NewRequest(request, []byte(test.body))
			rule := engine.Match(c.MatchRequest(request.Method, request.URL.EscapedPath()), input)
			if rule == nil || rule.ID() != test.id {
				t.Fatalf("Rule = %v, want %q", rule, test.id)
			}
			headers, body, err := rule.Render(input, test.media)
			if err != nil || string(body) != test.want || headers.Get("Content-Type") != test.media {
				t.Fatalf("render = %q, %v, %v", body, headers, err)
			}
		})
	}
}

func TestRuleMatchesAndRendersServerRequestHost(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "host.yaml", `version: 1
rules:
  - id: host
    enabled: true
    operationId: readMember
    match: {headers: {hOsT: {exact: members.example:8443}}}
    response:
      status: 200
      template: '{"host":{{toJson (.Request.Header "HOST")}},"hosts":{{toJson (.Request.Headers "host")}}}'
`)
	c := memberContract(t)
	engine, err := rules.Load(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "https://members.example:8443/members/1", nil)
	input := rules.NewRequest(request, nil)
	rule := engine.Match(c.MatchRequest(request.Method, request.URL.EscapedPath()), input)
	if rule == nil || rule.ID() != "host" {
		t.Fatalf("Host request matched %v, want host Rule", rule)
	}
	_, body, err := rule.Render(input, "application/json")
	if err != nil || string(body) != `{"host":"members.example:8443","hosts":["members.example:8443"]}` {
		t.Fatalf("render = %q, %v", body, err)
	}
}

func TestEngineKeepsRulesImmutableAcrossCallers(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "immutable.yaml", `version: 1
rules:
  - id: original
    enabled: true
    operationId: readMember
    response: {status: 200}
`)
	c := memberContract(t)
	for _, source := range []string{"list", "match"} {
		t.Run(source, func(t *testing.T) {
			engine, err := rules.Load(dir, c)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
			input := rules.NewRequest(request, nil)
			match := c.MatchRequest(request.Method, request.URL.EscapedPath())
			returned := engine.Rules()[0]
			if source == "match" {
				returned = engine.Match(match, input)
			}
			if returned == nil {
				t.Fatal("expected a Rule to be returned")
			}
			*returned = rules.Rule{}
			if rule := engine.Match(match, input); rule == nil || rule.ID() != "original" || rule.Status() != http.StatusOK {
				t.Fatalf("matched Rule changed after caller replaced its copy: %v", rule)
			}
			if rule := engine.Rules()[0]; rule.ID() != "original" || rule.Status() != http.StatusOK {
				t.Fatalf("listed Rule changed after caller replaced its copy: %v", rule)
			}
		})
	}
}

func TestRuleFixtureBytesStayPinned(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "fixtures")
	if err := os.MkdirAll(filepath.Join(root, "nested", "branch"), 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(root, "nested", "members.txt")
	if err := os.Symlink("nested/members.txt", filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/branch", filepath.Join(root, "branch")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "members.txt"), []byte("lexically resolved"), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(fixture, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("original bytes")
	writeRuleFile(t, dir, "fixture.yaml", `version: 1
rules:
  - id: file
    enabled: true
    operationId: readMember
    response: {status: 200, fixture: nested/members.txt}
  - id: relative-alias
    enabled: true
    operationId: readMember
    response: {status: 200, fixture: ./nested/members.txt}
  - id: symlink
    enabled: true
    operationId: readMember
    response: {status: 200, fixture: alias.txt}
  - id: symlink-parent
    enabled: true
    operationId: readMember
    response: {status: 200, fixture: branch/../members.txt}
`)
	c := memberContract(t)
	load := func() *rules.Engine {
		t.Helper()
		engine, err := rules.Load(dir, c)
		if err != nil {
			t.Fatal(err)
		}
		return engine
	}
	active := load()
	write("edited bytes")
	candidate := load()
	for _, test := range []struct {
		engine *rules.Engine
		want   string
	}{{active, "original bytes"}, {candidate, "edited bytes"}, {active, "original bytes"}} {
		loaded := test.engine.Rules()
		if len(loaded) != 4 {
			t.Fatalf("loaded %d Rules, want 4", len(loaded))
		}
		for _, rule := range loaded {
			want := test.want
			// Windows resolves parent components before following symlinks.
			if runtime.GOOS == "windows" && rule.ID() == "symlink-parent" {
				want = "lexically resolved"
			}
			headers, body, err := rule.Render(nil, "text/plain")
			if err != nil || string(body) != want || headers.Get("Content-Type") != "text/plain" {
				t.Fatalf("render %s = %q, %v, %v, want %q", rule.ID(), body, headers, err, want)
			}
			headers.Set("Content-Type", "application/xml")
			body[0] = '!'
		}
	}
}

func TestRuleActivationFixtureRejectsEscapes(t *testing.T) {
	for _, enabled := range []string{"true", "false"} {
		for _, test := range []string{"parent", "absolute", "symlink", "root symlink", "nested symlink", "dangling outside link", "directory"} {
			t.Run("enabled="+enabled+"/"+test, func(t *testing.T) {
				dir := t.TempDir()
				root := filepath.Join(dir, "fixtures")
				outside := filepath.Join(dir, "outside.txt")
				if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
					t.Fatal(err)
				}
				if test == "root symlink" {
					if err := os.Symlink(dir, root); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(root, 0o755); err != nil {
					t.Fatal(err)
				}
				path := "outside.txt"
				switch test {
				case "parent":
					path = "../outside.txt"
				case "absolute":
					path = outside
				case "symlink":
					if err := os.Symlink("../outside.txt", filepath.Join(root, path)); err != nil {
						t.Fatal(err)
					}
				case "dangling outside link":
					if err := os.Symlink("../absent.txt", filepath.Join(root, path)); err != nil {
						t.Fatal(err)
					}
				case "nested symlink":
					if err := os.Symlink("..", filepath.Join(root, "nested")); err != nil {
						t.Fatal(err)
					}
					path = "nested/outside.txt"
				case "directory":
					path = "."
				}
				writeRuleFile(t, dir, "fixture.yaml", "version: 1\nrules:\n  - id: escape\n    enabled: "+enabled+"\n    operationId: readMember\n    response: {status: 200, fixture: '"+path+"'}\n")
				if _, err := rules.Load(dir, memberContract(t)); err == nil || !strings.Contains(err.Error(), "Fixture") {
					t.Fatalf("load error = %v, want Fixture rejection", err)
				}
			})
		}
	}
}

func TestRuleActivationRejectsInvalidCompiledSyntax(t *testing.T) {
	for _, enabled := range []string{"true", "false"} {
		for _, test := range []struct {
			field, want string
		}{
			{"match: {query: {q: {regex: '(s3cr3tQ'}}}, response: {status: 200}", "invalid regex"},
			{`match: {body: [{path: '$.items[?(@.token == "s3cr3tQ")]', regex: '('}]}, response: {status: 200}`, "invalid regex for match.body"},
			{"match: {body: [{path: '$[s3cr3tQ', exists: true}]}, response: {status: 200}", "invalid JSONPath"},
			{"response: {status: 200, template: '{{s3cr3tQ}}'}", "invalid response template"},
		} {
			t.Run("enabled="+enabled+"/"+test.want, func(t *testing.T) {
				dir := t.TempDir()
				writeRuleFile(t, dir, "invalid.yaml", "version: 1\nrules: [{id: invalid, enabled: "+enabled+", operationId: readMember, "+test.field+"}]\n")
				_, err := rules.Load(dir, memberContract(t))
				if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "invalid.yaml") ||
					strings.Contains(err.Error(), "s3cr3tQ") {
					t.Fatalf("load error = %v, want safe %q context", err, test.want)
				}
			})
		}
	}
}

func TestRuleMatchesAndRendersConcurrently(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "shared.yaml", `version: 1
rules:
  - id: shared
    enabled: true
    operationId: readMember
    match: {body: [{path: '$.items[?(@.name == "Ada")].name', exact: 'Ada'}]}
    response:
      status: 200
      template: '{{toJson (index .Request.Body.items 0)}}'
`)
	c := memberContract(t)
	engine, err := rules.Load(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
	match := c.MatchRequest(request.Method, request.URL.EscapedPath())
	input := rules.NewRequest(request, []byte(`{"items":[{"name":"Ada"}]}`))
	for range 12 {
		t.Run("render", func(t *testing.T) {
			t.Parallel()
			rule := engine.Match(match, input)
			if rule == nil || rule.ID() != "shared" {
				t.Fatalf("matched Rule = %v", rule)
			}
			_, body, err := rule.Render(input, "application/json")
			if err != nil || string(body) != `{"name":"Ada"}` {
				t.Fatalf("render = %q, %v", body, err)
			}
		})
	}
}

func TestRuleActivationCompile(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "ordered.yaml", `version: 1
rules:
  - {id: high, enabled: false, operationId: readMember, priority: 99, response: {status: 200, fixture: absent.json}}
  - {id: equal, enabled: false, operationId: readMember, response: {status: 200}}
  - {id: active, enabled: true, operationId: readMember, response: {status: 200, body: original}}
`)
	c := memberContract(t)
	capture := new(inputs.Capture)
	defs, err := config.LoadRuleInputs(dir, capture)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := rules.Compile(dir, c, defs, capture)
	if err != nil {
		t.Fatal(err)
	}
	list := engine.Rules()
	if len(list) != 3 || list[0].ID() != "high" || list[1].ID() != "equal" || list[2].ID() != "active" || list[0].Enabled() || !list[2].Enabled() || !list[0].FixtureMissing() || list[2].FixtureMissing() || len(engine.MatcherWarnings()) != 0 {
		t.Fatalf("listed Rules = %+v, warnings = %+v", list, engine.MatcherWarnings())
	}
	if _, _, err := list[0].Render(nil, "application/json"); err == nil {
		t.Fatal("unresolved Fixture rendered as a body")
	}
	if !capture.Current() {
		t.Fatal("unchanged unresolved Fixture invalidated capture")
	}
	request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
	match := c.MatchRequest(request.Method, request.URL.EscapedPath())
	selected := engine.Match(match, rules.NewRequest(request, nil))
	if selected == nil || selected.ID() != "active" {
		t.Fatalf("matched Rule = %v", selected)
	}

	// A caller can reuse and edit its definitions when compiling a new candidate.
	defs[2].Enabled = false
	defs[2].Response.Body.JSON[1] = 'X'
	*defs[2].Response.Body.Text = "edited"
	for _, tc := range []struct{ media, want string }{{"application/json", `"original"`}, {"text/plain", "original"}} {
		_, data, err := selected.Render(nil, tc.media)
		if err != nil || string(data) != tc.want {
			t.Fatalf("compiled response changed: %s, %v", data, err)
		}
	}
	none, err := rules.Compile(dir, c, defs, nil)
	if err != nil || none.Match(match, rules.NewRequest(request, nil)) != nil {
		t.Fatalf("disabled-only match, err = %v", err)
	}
	defs[0].Enabled = true
	if _, err := rules.Compile(dir, c, defs, nil); err == nil {
		t.Fatal("enabled missing Fixture loaded")
	}
	if err := os.Mkdir(filepath.Join(dir, "fixtures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixtures", "absent.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if capture.Current() {
		t.Fatal("new empty Fixture did not invalidate missing dependency")
	}
}

func TestRuleActivationDisabledFixturePermission(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "fixtures")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "private.json")
	if err := os.WriteFile(path, nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, fs.ErrPermission) {
		t.Skip("filesystem allows the read")
	}
	writeRuleFile(t, dir, "draft.yaml", "version: 1\nrules: [{id: draft, enabled: false, operationId: readMember, response: {status: 200, fixture: private.json}}]\n")
	if _, err := rules.Load(dir, memberContract(t)); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unreadable disabled Fixture: %v", err)
	}
}

func TestRuleActivationCompileRejectsDuplicateIDs(t *testing.T) {
	def := config.Rule{ID: "shared", Enabled: true, OperationID: "readMember", Response: config.RuleResponse{Status: 200}}
	draft := def
	draft.Enabled = false
	if _, err := rules.Compile(t.TempDir(), memberContract(t), []config.Rule{def, draft}, nil); err == nil || !strings.Contains(err.Error(), "duplicate Rule ID") {
		t.Fatalf("direct compilation accepted duplicate IDs: %v", err)
	}
}

func TestRuleActivationInvalidFixtureNameWithMissingRoot(t *testing.T) {
	for _, path := range []string{`"invalid\0name"`, ".", "pending/", "pending/.."} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			writeRuleFile(t, dir, "draft.yaml", "version: 1\nrules: [{id: invalid, enabled: false, operationId: readMember, response: {status: 200, fixture: "+path+"}}]\n")
			if _, err := rules.Load(dir, memberContract(t)); err == nil || !strings.Contains(err.Error(), "Fixture") {
				t.Fatalf("invalid filename with absent Fixture root: %v", err)
			}
		})
	}
}

func TestRuleMatcherDescriptionsDoNotExposeOrMutateMatchers(t *testing.T) {
	dir := t.TempDir()
	writeRuleFile(t, dir, "members.yaml", `version: 1
rules:
  - id: members
    enabled: true
    operationId: readMember
    match: {headers: {Authorization: {exact: secret}}}
    response: {status: 200}
`)
	c := memberContract(t)
	engine, err := rules.Load(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	first := engine.Rules()[0].MatcherDescriptions()
	want := []string{`match.header["authorization"] exact`}
	if !slices.Equal(first, want) {
		t.Fatalf("matcher descriptions = %v, want %v", first, want)
	}
	first[0] = "changed by caller"
	if again := engine.Rules()[0].MatcherDescriptions(); !slices.Equal(again, want) {
		t.Fatalf("caller changed matcher descriptions: %v", again)
	}
	request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
	request.Header.Set("Authorization", "secret")
	match := c.MatchRequest(request.Method, request.URL.EscapedPath())
	if selected := engine.Match(match, rules.NewRequest(request, nil)); selected == nil || selected.ID() != "members" {
		t.Fatalf("inspection changed Rule matching: %v", selected)
	}
}
