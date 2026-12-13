package validation_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
)

func TestNegotiateSelectedResponse(t *testing.T) {
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{{
		ID: "readMember", Method: http.MethodGet, Path: "/member",
		Responses: []contract.ResponseDeclaration{
			{Key: "200", MediaTypes: []string{"application/*", "text/plain", "application/vnd.member+json", "application/json"}},
			{Key: "201", MediaTypes: []string{"text/plain", "application/vnd.member+json"}},
			{Key: "202", MediaTypes: []string{"application/xml"}},
			{Key: "204", MediaTypes: []string{"application/json"}},
			{Key: "304", MediaTypes: []string{"application/json"}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.ResolveOperation("readMember")
	for _, tc := range []struct {
		name    string
		status  int
		accept  []string
		mode    config.ValidationMode
		rule    *validation.RuleRepresentation
		media   string
		warning bool
		reject  bool
	}{
		{name: "absent prefers JSON", status: 200, media: "application/json"},
		{name: "absent prefers suffix JSON when JSON unavailable", status: 201, media: "application/vnd.member+json"},
		{name: "absent falls back to first concrete type", status: 202, media: "application/xml"},
		{name: "unrestricted positive wildcard uses absent order", status: 200, accept: []string{"*/*;q=0.4"}, media: "application/json"},
		{name: "quality across header lines", status: 200, accept: []string{"application/json;q=0.4", "text/plain;q=0.9"}, media: "text/plain"},
		{name: "specificity overrides broader quality", status: 200, accept: []string{"application/json;q=0.2, application/*;q=0.8"}, media: "application/vnd.member+json"},
		{name: "specific match wins tied quality", status: 200, accept: []string{"application/*, application/vnd.member+json"}, media: "application/vnd.member+json"},
		{name: "specific zero excludes JSON despite wildcard", status: 200, accept: []string{"application/json;q=0, */*"}, media: "application/vnd.member+json"},
		{name: "parameterized match can exclude the given representation", status: 200, rule: &validation.RuleRepresentation{HasBody: true, MediaType: "text/plain; charset=UTF-8"}, accept: []string{"text/plain; charset=utf-8;q=0, text/plain;q=1"}, reject: true},
		{name: "commas inside quoted media parameters", status: 200, rule: &validation.RuleRepresentation{HasBody: true, MediaType: `text/plain; label="a,b"`}, accept: []string{`text/plain; label="a,b", application/json`}, media: `text/plain; label="a,b"`},
		{name: "media on another status is not offered", status: 200, accept: []string{"application/xml"}, reject: true},
		{name: "warning picks the first concrete declaration", status: 200, accept: []string{"application/xml"}, mode: config.Warning, warning: true, media: "text/plain"},
		{name: "disabled uses absent selection", status: 200, accept: []string{"application/xml"}, mode: config.Disabled, media: "application/json"},
		{name: "204 skips negotiation", status: 204, accept: []string{"application/xml"}},
		{name: "304 skips negotiation", status: 304, accept: []string{"application/xml"}, rule: &validation.RuleRepresentation{HasBody: true, MediaType: "application/xml"}},
		{name: "Rule without body skips negotiation", status: 200, accept: []string{"application/xml"}, rule: &validation.RuleRepresentation{MediaType: "application/json"}},
		{name: "typed Rule offers its own type for undeclared status", status: 418, accept: []string{"text/plain"}, rule: &validation.RuleRepresentation{HasBody: true, MediaType: "text/plain"}, media: "text/plain"},
		{name: "typed Rule offers only its own type", status: 200, accept: []string{"application/json"}, rule: &validation.RuleRepresentation{HasBody: true, MediaType: "text/plain"}, reject: true},
		{name: "warning uses explicitly typed Rule fallback", status: 200, accept: []string{"application/json"}, rule: &validation.RuleRepresentation{HasBody: true, MediaType: "text/plain"}, mode: config.Warning, warning: true, media: "text/plain"},
		{name: "untyped Rule uses sole declared representation", status: 202, rule: &validation.RuleRepresentation{HasBody: true}, media: "application/xml"},
		{name: "untyped Rule with undeclared status infers no type", status: 418, rule: &validation.RuleRepresentation{HasBody: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			if mode == "" {
				mode = config.Strict
			}
			selection, _ := op.SelectResponse(tc.status, 0)
			got := validation.NegotiateResponse(&op, selection, tc.accept, mode, tc.rule)
			if got.Err != nil || got.MediaType != tc.media || (got.Problem != nil) != tc.reject || (len(got.Violations) == 1) != (tc.warning || tc.reject) {
				t.Fatalf("got %+v, want media %q, reject %t, warning %t", got, tc.media, tc.reject, tc.warning)
			}
			if tc.reject && (got.Problem.Status != http.StatusNotAcceptable || !strings.HasSuffix(got.Problem.Type, "/not-acceptable") || got.Problem.OperationAnchor != op.Anchor()) {
				t.Errorf("unexpected Accept rejection: %+v", got.Problem)
			}
			if len(got.Violations) != 0 && got.Violations[0].Direction != validation.InboundDirection {
				t.Errorf("Accept is an inbound violation: %+v", got.Violations)
			}
		})
	}
	t.Run("ambiguous untyped Rule is invalid in every mode", func(t *testing.T) {
		selection, _ := op.SelectResponse(200, 0)
		for _, mode := range []config.ValidationMode{config.Strict, config.Warning, config.Disabled} {
			got := validation.NegotiateResponse(&op, selection, nil, mode, &validation.RuleRepresentation{HasBody: true})
			if got.Err == nil || got.Problem != nil || got.MediaType != "" {
				t.Errorf("mode %s got %+v, want an ambiguous media error", mode, got)
			}
		}
	})
}
