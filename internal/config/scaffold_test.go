package config_test

import (
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/rules"
)

func TestScaffoldRoundTrip(t *testing.T) {
	for _, raw := range []string{"null", `"null"`, `{"a":[true,9007199254740993,null],"b":"2024-12-14","c":"\u003c\u003c","d":{}}`, `"true"`} {
		t.Run(raw, func(t *testing.T) {
			input := config.Rule{ID: "item-200", OperationID: "item", Response: config.RuleResponse{
				Status: 200, Headers: map[string]string{"Content-Type": "application/json"}, Body: &config.InlineBody{JSON: []byte(raw)},
			}}
			data, err := config.EncodeStarterRule(input)
			if err != nil {
				t.Fatal(err)
			}
			defs, err := config.DecodeRuleFile("item.yaml", data)
			if err != nil || len(defs) != 1 {
				t.Fatalf("%s: %v", data, err)
			}
			r := defs[0]
			if r.Filename != "item.yaml" || r.ID != input.ID || r.Enabled || r.Priority != 0 || len(r.Predicates) > 0 ||
				r.OperationID != "item" ||
				r.Response.Status != 200 || r.Response.Headers["Content-Type"] != "application/json" || r.Response.Body == nil ||
				string(r.Response.Body.JSON) != raw || !strings.Contains(string(data), "priority: 0") {
				t.Fatalf("lossy Rule: %+v\n%s", r, data)
			}
		})
	}
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{{Method: "GET", Path: "/item"}})
	if err != nil {
		t.Fatal(err)
	}
	input := config.Rule{ID: "get-item-200", Method: "GET", Path: "/item", Response: config.RuleResponse{Status: 200, Fixture: "item.json"}}
	data, err := config.EncodeStarterRule(input)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := config.DecodeRuleFile("item.yaml", data)
	if err != nil || len(defs) != 1 {
		t.Fatalf("%s: %v", data, err)
	}
	staged := []byte("null")
	r, err := rules.CompileStarter(c, defs[0], staged)
	if err != nil {
		t.Fatal(err)
	}
	staged[0] = 'x'
	_, body, err := r.Render(nil, "application/json")
	if err != nil || string(body) != "null" || r.ConfiguredAnchor() != "GET /item" || r.Enabled() {
		t.Fatalf("compiled %s: %v", body, err)
	}
	for _, invalid := range []string{"version: 1\nrules: [{id: a, response: {status: 200}}]", "version: 1\nrules: []\nunknown: true", "version: 1\nrules: []\n---\nversion: 1"} {
		if _, err := config.DecodeRuleFile("bad.yaml", []byte(invalid)); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
