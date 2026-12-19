package application

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/persistence"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/runtime"
	"github.com/czen/specmoor/internal/validation"
)

type StartOptions struct {
	StartDir  string
	ConfigDir string
	Mode      config.ValidationMode
}

type Event struct {
	Type            string                 `json:"type"`
	Address         string                 `json:"address,omitempty"`
	GenerationSeed  int64                  `json:"generationSeed,omitempty"`
	OperationAnchor string                 `json:"operationAnchor,omitempty"`
	Violations      []validation.Violation `json:"violations,omitempty"`
	Warnings        []string               `json:"warnings,omitempty"`
	Reconciliation  *reconciliation.Result `json:"reconciliation,omitempty"`
}

// ReconciliationConflictError means a candidate was ineligible for activation.
type ReconciliationConflictError struct{ Result reconciliation.Result }

func (e *ReconciliationConflictError) Error() string {
	return fmt.Sprintf("Reconciliation found %d conflict(s)", e.Result.ConflictCount)
}

// Start compiles and serves a Service until ctx is cancelled. The optional report
// callback can be called concurrently by requests and should return promptly.
func Start(ctx context.Context, options StartOptions, report func(Event)) error {
	return start(ctx, options, report, (libopenapi.Loader{}).Compile)
}

func start(ctx context.Context, options StartOptions, report func(Event), compile compileContract) error {
	switch options.Mode {
	case "", config.Strict, config.Warning, config.Disabled:
	default:
		return fmt.Errorf("invalid validation mode %q", options.Mode)
	}
	service, err := loadService(options.StartDir, options.ConfigDir, compile)
	if err != nil {
		return err
	}
	holder := &runtime.Holder{}
	snapshot := runtime.NewSnapshot(service.Contract, func(request *http.Request, match contract.RequestMatch, body []byte, preferred generator.Preference) runtime.Response {
		result := service.evaluateMatchedResponse(request, match, body, options.Mode, preferred)
		if report != nil {
			reportResponseWarnings(result, report)
		}
		source := string(result.FallbackSource)
		if result.RuleID != "" {
			source = "rule"
		}
		return runtime.Response{
			Status: result.Status, Headers: result.Headers, Body: result.Body, Problem: result.Problem, Err: result.Err,
			RuleID: result.RuleID, Source: source, InboundMode: result.InboundMode, OutboundMode: result.OutboundMode, Violations: result.Violations,
		}
	}, service.Close)
	result, err := service.Reconcile(nil, options.Mode)
	if err != nil || !result.Passed() {
		snapshot.Close()
		if err != nil {
			return err
		}
		return &ReconciliationConflictError{Result: result}
	}
	store, err := persistence.OpenWriter(ctx, historyPath(service.Config.Directory), service.Config.History.MaxEntries, service.Contract.Sources().Paths()...)
	if err != nil {
		snapshot.Close()
		return fmt.Errorf("open local history: %w", err)
	}
	history := &runtime.History{Store: store, Policy: service.Config.History}
	defer history.Close()
	holder.Swap(snapshot)
	defer holder.Close()
	if report != nil {
		history.ReportFailure = func() { report(Event{Type: "history-write-failed"}) }
	}

	address := net.JoinHostPort(service.Config.Server.Host, strconv.Itoa(service.Config.Server.Port))
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("listen for Service: %w", err)
	}
	server := runtime.NewServer(holder, history)
	return server.Run(ctx, listener, func() {
		if report != nil {
			if len(service.Warnings) != 0 || len(result.Violations) != 0 || len(result.MigrationHints) != 0 {
				report(Event{Type: "startup-diagnostics", Warnings: service.Warnings, Reconciliation: &result})
			}
			report(Event{Type: "listener-ready", Address: listener.Addr().String(), GenerationSeed: service.EffectiveGenerationSeed()})
		}
	})
}

func reportResponseWarnings(result ResponseResult, report func(Event)) {
	var warnings []validation.Violation
	for _, violation := range result.Violations {
		if (violation.Direction == validation.InboundDirection && result.InboundMode == config.Warning) ||
			(violation.Direction == validation.OutboundDirection && result.OutboundMode == config.Warning) {
			warnings = append(warnings, violation)
		}
	}
	if len(warnings) != 0 {
		report(Event{Type: "contract-violation", OperationAnchor: result.Match.Operation.Anchor(), Violations: warnings})
	}
}
