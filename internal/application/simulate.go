package application

import (
	"errors"
	"net/http"
	"strings"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/persistence"
	"github.com/czen/specmoor/internal/runtime"
)

// Simulation describes the reconciled on-disk candidate and its response.
// A blocking Reconciliation has no evaluated response.
type Simulation struct {
	OperationAnchor, EnabledRuleID, RuleID, Source string
	Response                                       runtime.Response
	OutboundValidationFailed                       bool
	Reconciliation                                 *ReconciliationResult
	Warnings                                       []string
}

// Simulate evaluates one request with an optional, candidate-local Rule activation.
func Simulate(in Input, msg Message, enableID string) (Simulation, error) {
	if in.ContractPath != "" && enableID != "" {
		return Simulation{}, errors.New("temporary Rule activation requires a Service")
	}
	req, err := http.NewRequest(msg.Method, msg.Path, nil)
	if err != nil || !strings.HasPrefix(msg.Path, "/") || strings.HasPrefix(msg.Path, "//") || req.URL.EscapedPath() != msg.Path {
		return Simulation{}, errors.New("invalid request method or path")
	}
	req.Header = msg.Header.Clone()
	req.Host = req.Header.Get("Host")
	req.URL.RawQuery = msg.Query.Encode()
	cfg, err := resolveInput(in)
	if err != nil {
		return Simulation{}, err
	}
	service, err := compileCandidate(cfg, (libopenapi.Loader{}).CompileInputs, nil, enableID)
	if err != nil {
		return Simulation{}, err
	}
	defer service.Close()
	reconciliation, err := service.Reconcile(nil, "")
	if err != nil {
		return Simulation{}, err
	}
	sim := Simulation{EnabledRuleID: enableID, Reconciliation: &reconciliation, Warnings: service.Warnings}
	if !reconciliation.Passed() {
		return sim, nil
	}

	evaluated := service.EvaluateResponse(req, msg.Body, "", runtime.ParsePrefer(req.Header.Values("Prefer")))
	op := evaluated.Match.Operation
	if op != nil {
		sim.OperationAnchor = op.Anchor()
	}
	// Capture validation failures before response preparation can add a Problem.
	sim.OutboundValidationFailed = (evaluated.OutboundMode == config.Strict || evaluated.OutboundMode == config.Warning) &&
		(evaluated.Err != nil || evaluated.Problem != nil)
	response := runtime.PrepareResponse(evaluated.runtimeResponse(), op)
	if req.Method == http.MethodHead {
		response.Body = nil
	}
	// Use the same Contract-aware credential classification as HTTP history.
	metadata := persistence.Entry{ResponseHeaders: response.Headers.Clone()}
	metadata.ClassifyCredentials(service.Contract)
	metadata.MaskCredentials(service.Contract)
	// Simulation always masks proxy credentials in the displayed response.
	for i := range metadata.ResponseHeaders["Proxy-Authorization"] {
		metadata.ResponseHeaders["Proxy-Authorization"][i] = "[REDACTED]"
	}
	response.Headers = metadata.ResponseHeaders
	sim.Response, sim.RuleID, sim.Source = response, response.RuleID, response.Source
	return sim, nil
}
