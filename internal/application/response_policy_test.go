package application_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/validation"
)

func TestResponsePoliciesKeepInboundAndOutboundModesIndependent(t *testing.T) {
	service := responseService(t, "3.1.0", "validation: {mode: warning}\noperations: {readMember: {validationMode: strict}}\n")
	request := httptest.NewRequest(http.MethodGet, "/members/1", nil)
	matched := service.ValidateRequest(request, config.Disabled)
	op := matched.Match.Operation
	if op == nil || matched.Mode != config.Strict {
		t.Fatalf("Operation override did not apply: %+v", matched)
	}
	selection, ok := op.SelectResponse(0, 207)
	if !ok || selection.Status != 207 || selection.Declaration.Key != "2XX" {
		t.Fatalf("preferred status from loaded range = %+v, %t", selection, ok)
	}
	selection, ok = op.SelectResponse(0, 418)
	if !ok || selection.Status != 200 || selection.Declaration.Key != "200" {
		t.Fatalf("invalid preference did not fall back to lowest concrete 2xx: %+v, %t", selection, ok)
	}

	rule := validation.RuleRepresentation{HasBody: true, MediaType: "application/json"}
	for _, mode := range []config.ValidationMode{config.Strict, config.Warning, config.Disabled} {
		t.Run(string(mode), func(t *testing.T) {
			got := service.NegotiateResponse(op, selection, []string{"text/plain"}, config.Disabled, &rule)
			if got.Problem == nil || got.Problem.Status != http.StatusNotAcceptable {
				t.Fatalf("strict inbound Accept with %s outbound policy = %+v", mode, got)
			}

			headers := http.Header{"Content-Type": {"application/json"}, "X-Trace": {"10"}}
			bad := []byte(`{"id":"raw-secret","display":"Mi"}`)
			result := service.CheckResponse(op, selection.Status, headers, bad, config.Disabled, mode)
			if result.Err != nil || result.Mode != mode {
				t.Fatalf("outbound mode = %+v, want %s", result, mode)
			}
			switch mode {
			case config.Strict:
				if result.Problem == nil || result.Problem.Status != http.StatusInternalServerError ||
					result.Problem.Type != "https://specmoor.dev/problems/response-contract-violation" ||
					result.Problem.OperationAnchor != op.Anchor() ||
					result.ProblemHeaders.Get("X-SpecMoor-Error") != "response-contract-violation" ||
					result.ProblemHeaders.Get("Content-Type") != validation.ProblemMediaType ||
					len(result.Problem.Violations) != 1 || len(result.Violations) != 1 {
					t.Fatalf("strict outbound rejection = %+v", result)
				}
				encoded, _ := json.Marshal(result.Problem)
				if strings.Contains(string(encoded), "raw-secret") {
					t.Errorf("outbound problem exposed the invalid value: %s", encoded)
				}
			case config.Warning:
				if result.Problem != nil || len(result.Violations) != 1 || len(result.ProblemHeaders) != 0 {
					t.Fatalf("warning outbound findings = %+v", result)
				}
			case config.Disabled:
				if result.Problem != nil || len(result.Violations) != 0 || len(result.ProblemHeaders) != 0 {
					t.Fatalf("disabled outbound checks = %+v", result)
				}
			}
		})
	}
	headers := http.Header{"Content-Type": {"text/plain"}}
	undeclared, _ := service.Contract.ResolveOperation("readUndeclared")
	undeclaredStatus, _ := undeclared.SelectResponse(418, 0)
	typedRule := validation.RuleRepresentation{HasBody: true, MediaType: "text/plain"}
	inbound := service.NegotiateResponse(&undeclared, undeclaredStatus, []string{"text/plain"}, "", &typedRule)
	if inbound.MediaType != "text/plain" || inbound.Problem != nil {
		t.Fatalf("explicit Rule media for undeclared status = %+v", inbound)
	}
	outbound := service.CheckResponse(&undeclared, 418, headers, []byte("response"), "", "")
	if outbound.Mode != config.Warning || outbound.Problem != nil || len(outbound.Violations) != 1 ||
		outbound.Violations[0].Kind != validation.StatusViolation {
		t.Fatalf("Service warning mode on undeclared status = %+v", outbound)
	}
	outbound = service.CheckResponse(&undeclared, 418, headers, []byte("response"), config.Strict, "")
	if outbound.Mode != config.Strict || outbound.Problem == nil {
		t.Fatalf("CLI strict override on undeclared status = %+v", outbound)
	}
	outbound = service.CheckResponse(op, selection.Status, nil, nil, config.Disabled, "")
	if outbound.Mode != config.Strict || outbound.Problem == nil {
		t.Fatalf("Operation strict override on selected status = %+v", outbound)
	}
}
