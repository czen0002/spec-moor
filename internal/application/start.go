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
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/persistence"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/runtime"
	"github.com/czen/specmoor/internal/specdiff"
	"github.com/czen/specmoor/internal/validation"
	"github.com/czen/specmoor/internal/watch"
)

type StartOptions struct {
	StartDir       string
	ConfigDir      string
	Mode           ValidationMode
	Host           *string
	Port           *int
	Seed           *int64
	IgnoreExamples *bool
	Watch          *bool
}

type Event struct {
	Type            string                 `json:"type"`
	Reason          string                 `json:"reason,omitempty"`
	Diff            *ReloadDiff            `json:"diff,omitempty"`
	Address         string                 `json:"address,omitempty"`
	GenerationSeed  int64                  `json:"generationSeed,omitempty"`
	OperationAnchor string                 `json:"operationAnchor,omitempty"`
	Violations      []validation.Violation `json:"violations,omitempty"`
	Warnings        []string               `json:"warnings,omitempty"`
	Reconciliation  *reconciliation.Result `json:"reconciliation,omitempty"`
}

// ReloadDiff summarizes the comparison of two captured Contract revisions.
type ReloadDiff struct {
	BreakingCount int                         `json:"breakingCount"`
	Changes       []ReloadChange              `json:"changes"`
	ImpactedRules []reconciliation.RuleImpact `json:"impactedRules"`
}

type ReloadChange struct {
	Code             string                   `json:"code"`
	Breaking         bool                     `json:"breaking"`
	OperationAnchors []string                 `json:"operationAnchors"`
	BaseLocation     *specdiff.SourceLocation `json:"baseLocation"`
	RevisionLocation *specdiff.SourceLocation `json:"revisionLocation"`
}

// ReconciliationConflictError means a candidate was ineligible for activation.
type ReconciliationConflictError struct{ Result reconciliation.Result }

func (e *ReconciliationConflictError) Error() string {
	return fmt.Sprintf("Reconciliation found %d conflict(s)", e.Result.ConflictCount)
}

// Start compiles and serves a Service until ctx is cancelled. The optional report
// callback can be called concurrently by requests and should return promptly.
func Start(ctx context.Context, options StartOptions, report func(Event)) error {
	return start(ctx, options, report, (libopenapi.Loader{}).CompileInputs, func() (reloadWatcher, error) {
		return watch.New()
	})
}

func start(ctx context.Context, options StartOptions, report func(Event), compile compileContract, openWatcher func() (reloadWatcher, error)) error {
	switch options.Mode {
	case "", config.Strict, config.Warning, config.Disabled:
	default:
		return fmt.Errorf("invalid validation mode %q", options.Mode)
	}
	if options.Port != nil && (*options.Port < 0 || *options.Port > 65535) {
		return fmt.Errorf("invalid Service port %d", *options.Port)
	}
	var watcher reloadWatcher
	if options.Watch == nil || *options.Watch {
		var err error
		watcher, err = openWatcher()
		if err != nil {
			return fmt.Errorf("open Service watcher: %w", err)
		}
		defer watcher.Close()
	}
	generation := options.generationOverrides()
	prepared, err := prepareStartupService(ctx, options, compile, generation, watcher)
	if err != nil {
		return err
	}

	service, result := prepared.service, prepared.reconciliation
	cfg := service.Config
	snapshot := serviceSnapshot(service, options.Mode, report)
	holder := &runtime.Holder{}
	store, err := persistence.OpenWriter(ctx, historyPath(cfg.Directory), cfg.History.MaxEntries, service.Contract.Sources().Paths()...)
	if err != nil {
		snapshot.Close()
		return fmt.Errorf("open local history: %w", err)
	}
	history := &runtime.History{Store: store, Policy: cfg.History}
	defer history.Close()
	holder.Swap(snapshot)
	defer holder.Close()
	if report != nil {
		history.ReportFailure = func() { report(Event{Type: "history-write-failed"}) }
	}

	host, port := cfg.Server.Host, cfg.Server.Port
	if options.Host != nil {
		host = *options.Host
	}
	if options.Port != nil {
		port = *options.Port
	}
	address := net.JoinHostPort(host, strconv.Itoa(port))
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("listen for Service: %w", err)
	}
	server := runtime.NewServer(holder, history)
	return server.Run(ctx, listener, func() {
		if report != nil {
			if len(service.Warnings) != 0 || len(result.OrphanedRules) != 0 || len(result.Violations) != 0 || len(result.MigrationHints) != 0 {
				report(Event{Type: "startup-diagnostics", Warnings: service.Warnings, Reconciliation: &result})
			}
			report(Event{Type: "listener-ready", Address: listener.Addr().String(), GenerationSeed: service.EffectiveGenerationSeed()})
		}
		if watcher != nil {
			reloadCtx, cancel := context.WithCancel(ctx)
			coordinator := reloadCoordinator{
				startup: cfg, generation: generation, mode: options.Mode, compile: compile, report: report,
				watcher: watcher, holder: holder, activePaths: prepared.capture.Paths(),
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				coordinator.run(reloadCtx)
			}()
			server.BeforeDrain = func() {
				cancel()
				<-done
			}
		}
	})
}

type startupService struct {
	service        *Service
	reconciliation reconciliation.Result
	capture        *inputs.Capture
}

func prepareStartupService(ctx context.Context, options StartOptions, compile compileContract, generation func(config.Generation) config.Generation, watcher reloadWatcher) (startupService, error) {
	for {
		if err := ctx.Err(); err != nil {
			return startupService{}, err
		}
		var capture *inputs.Capture
		if watcher != nil {
			capture = new(inputs.Capture)
		}
		cfg, err := config.LoadServiceInputs(options.StartDir, options.ConfigDir, capture)
		if err != nil {
			return startupService{}, err
		}
		// Discovery selects a Service once, even if its configuration is replaced.
		options.ConfigDir = cfg.Directory
		cfg.Generation = generation(cfg.Generation)
		service, err := compileService(cfg, compile, capture)
		if err != nil {
			return startupService{}, err
		}
		result, err := service.Reconcile(nil, options.Mode)
		if err != nil || !result.Passed() {
			service.Close()
			if err != nil {
				return startupService{}, err
			}
			return startupService{}, &ReconciliationConflictError{Result: result}
		}
		if watcher == nil {
			return startupService{service, result, capture}, nil
		}
		if err := watcher.Update(capture.Paths()); err != nil {
			service.Close()
			return startupService{}, fmt.Errorf("register Service watches: %w", err)
		}
		if capture.Current() {
			return startupService{service, result, capture}, nil
		}
		service.Close()
	}
}

func (options StartOptions) generationOverrides() func(config.Generation) config.Generation {
	seed, ignoreExamples := options.Seed, options.IgnoreExamples
	if seed != nil {
		value := *seed
		seed = &value
	}
	if ignoreExamples != nil {
		value := *ignoreExamples
		ignoreExamples = &value
	}
	return func(settings config.Generation) config.Generation {
		if seed != nil {
			settings.Seed = *seed
		}
		if ignoreExamples != nil {
			settings.IgnoreExamples = *ignoreExamples
		}
		return settings
	}
}

func serviceSnapshot(service *Service, mode config.ValidationMode, report func(Event)) *runtime.Snapshot {
	return runtime.NewSnapshot(service.Contract, func(request *http.Request, match contract.RequestMatch, body []byte, preferred generator.Preference) runtime.Response {
		result := service.evaluateMatchedResponse(request, match, body, mode, preferred)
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
