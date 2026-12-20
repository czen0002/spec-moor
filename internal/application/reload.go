package application

import (
	"context"
	"errors"
	"time"

	"github.com/czen/specmoor/internal/adapters/oasdiff"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/reconciliation"
	"github.com/czen/specmoor/internal/runtime"
	"github.com/czen/specmoor/internal/specdiff"
)

const reloadDebounce = 150 * time.Millisecond

type reloadWatcher interface {
	Changed() <-chan struct{}
	InputsChanged() bool
	Update([]inputs.Path) error
	Close()
}

type reloadCoordinator struct {
	startup     config.Service
	generation  func(config.Generation) config.Generation
	mode        config.ValidationMode
	compile     compileContract
	report      func(Event)
	watcher     reloadWatcher
	holder      *runtime.Holder
	activePaths []inputs.Path
}

func (r *reloadCoordinator) run(ctx context.Context) {
	events := r.watcher.Changed()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	pending := false
	for {
		if !pending {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !r.watcher.InputsChanged() {
					continue
				}
			case _, ok := <-events:
				if !ok {
					return
				}
			}
		}
		timer := time.NewTimer(reloadDebounce)
	debounce:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case _, ok := <-events:
				if !ok {
					timer.Stop()
					return
				}
				timer.Reset(reloadDebounce)
			case <-timer.C:
				break debounce
			}
		}
		pending = r.reload(ctx)
	}
}

// reload returns true when inputs changed during evaluation and need a follow-up.
func (r *reloadCoordinator) reload(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	capture := new(inputs.Capture)
	candidate, event := r.evaluate(capture)
	if candidate != nil {
		defer func() {
			if candidate != nil {
				candidate.Close()
			}
		}()
	}
	if ctx.Err() != nil {
		return false
	}
	paths := capture.Paths()
	recovery := make([]inputs.Path, 0, len(r.activePaths)+len(paths))
	recovery = append(recovery, r.activePaths...)
	recovery = append(recovery, paths...)
	if err := r.watcher.Update(recovery); err != nil {
		event.Type = "reload-rejected"
		event.Reason = "watch-update-failed"
	}
	if !capture.Current() {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	if event.Type == "reload-accepted" {
		event.GenerationSeed = candidate.EffectiveGenerationSeed()
		snapshot := serviceSnapshot(candidate, r.mode, r.report)
		if !r.holder.Swap(snapshot) {
			return false
		}
		candidate = nil
		r.activePaths = paths
		if err := r.watcher.Update(paths); err != nil {
			event.Warnings = append(event.Warnings, "could not update the active Service watches")
		}
	} else if candidate != nil {
		candidate.Close()
		candidate = nil
	}
	if r.report != nil {
		r.report(event)
	}
	return false
}

func (r *reloadCoordinator) evaluate(capture *inputs.Capture) (*Service, Event) {
	event := Event{Type: "reload-rejected"}
	cfg, err := config.LoadServiceInputs("", r.startup.Directory, capture)
	if err != nil {
		event.Reason = "configuration-load-failed"
		return nil, event
	}
	if cfg.Server != r.startup.Server {
		event.Warnings = append(event.Warnings, "server settings changed and require restart")
	}
	if cfg.History != r.startup.History {
		event.Warnings = append(event.Warnings, "history settings changed and require restart")
	}
	cfg.Server, cfg.History = r.startup.Server, r.startup.History
	cfg.Generation = r.generation(cfg.Generation)
	candidate, err := compileService(cfg, r.compile, capture)
	if err != nil {
		var loadError *contract.LoadError
		event.Reason = "service-load-failed"
		if errors.As(err, &loadError) {
			event.Reason = "contract-load-failed"
		}
		return nil, event
	}

	active, release, ok := r.holder.Acquire()
	if !ok {
		event.Reason = "active-snapshot-unavailable"
		return candidate, event
	}
	defer release()
	base, revision := active.Contract().Sources(), candidate.Contract.Sources()
	if base.Digest() != revision.Digest() {
		diff, err := (oasdiff.Differ{}).Compare(base, revision)
		if err != nil {
			event.Warnings = append(event.Warnings, "semantic diff unavailable for the captured Contracts")
		} else {
			event.Diff = projectReloadDiff(diff, reconciliation.ImpactedRules(active.Contract(), candidate.ruleEngine, diff))
		}
	}
	result, err := candidate.Reconcile(active.Contract(), r.mode)
	event.Warnings = append(event.Warnings, candidate.Warnings...)
	event.Reconciliation = &result
	switch {
	case err != nil:
		event.Reason = "reconciliation-failed"
	case !result.Passed():
		event.Reason = "reconciliation-conflict"
	default:
		event.Type = "reload-accepted"
	}
	return candidate, event
}

func projectReloadDiff(diff specdiff.Report, impacted []reconciliation.RuleImpact) *ReloadDiff {
	changes := make([]ReloadChange, 0, len(diff.Changes))
	for _, change := range diff.Changes {
		changes = append(changes, ReloadChange{
			Code: change.Code, Breaking: change.Breaking, OperationAnchors: change.OperationAnchors,
			BaseLocation: change.BaseLocation, RevisionLocation: change.RevisionLocation,
		})
	}
	return &ReloadDiff{BreakingCount: diff.BreakingCount, Changes: changes, ImpactedRules: impacted}
}
