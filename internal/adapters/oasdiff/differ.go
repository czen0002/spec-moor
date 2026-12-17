// Package oasdiff compares captured Contracts with the pinned diff engine.
package oasdiff

import (
	"cmp"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/checker"
	"github.com/oasdiff/oasdiff/diff"
)

type Differ struct{}

var _ specdiff.Differ = Differ{}

func (Differ) Compare(base, revision contract.SourceBundle) (specdiff.Report, error) {
	report := specdiff.Report{Changes: []specdiff.Change{}, RemovedOperations: []specdiff.RemovedOperation{}}
	if base.Digest() == revision.Digest() {
		return report, nil
	}
	before, err := loadBundle(base)
	if err != nil {
		return report, fmt.Errorf("compare baseline Contract %q: %w", base.Root(), err)
	}
	after, err := loadBundle(revision)
	if err != nil {
		return report, fmt.Errorf("compare revision Contract %q: %w", revision.Root(), err)
	}
	delta, sources, err := diff.GetWithOperationsSourcesMap(diff.NewConfig(), before, after)
	if err != nil {
		return report, fmt.Errorf("compare captured Contracts: %w", err)
	}

	if delta == nil {
		return report, nil
	}
	localize := checker.NewDefaultLocalizer()
	checkedOperations := make(map[diff.Endpoint]bool)
	for _, finding := range checker.CheckBackwardCompatibilityUntilLevel(checker.NewConfig(checker.GetAllChecks()), delta, sources, checker.INFO) {
		change := specdiff.Change{
			Code: finding.GetId(), Summary: finding.GetUncolorizedText(localize), Breaking: finding.IsBreaking(),
			OperationAnchors: []string{},
			BaseLocation:     checkerLocation(finding.GetBaseSource()),
			RevisionLocation: checkerLocation(finding.GetRevisionSource()),
		}
		if change.Code == checker.EndpointAddedId {
			change.Summary = "Operation added"
		}
		if method := finding.GetOperation(); method != "" {
			operation := diff.Endpoint{Method: method, Path: finding.GetPath()}
			checkedOperations[operation] = true
			path := revisionOperationPath(delta.PathsDiff, after.Spec.Paths, operation)
			change.OperationAnchors = append(change.OperationAnchors, operationAnchor(finding.GetOperationId(), method, path))
		}
		if change.Breaking {
			report.BreakingCount++
		}
		report.Changes = append(report.Changes, change)
	}
	if delta.EndpointsDiff != nil {
		for _, operation := range delta.EndpointsDiff.Deleted {
			removed := before.Spec.Paths.Value(operation.Path).GetOperation(operation.Method)
			anchor := operationAnchor(removed.OperationID, operation.Method, operation.Path)
			report.RemovedOperations = append(report.RemovedOperations, specdiff.RemovedOperation{
				Anchor: anchor, Method: operation.Method, Path: operation.Path,
			})
			if !checkedOperations[operation] {
				report.Changes = append(report.Changes, specdiff.Change{
					Code: "operation-removed", Summary: "Operation removed",
					OperationAnchors: []string{anchor}, BaseLocation: originLocation(removed.Origin),
				})
			}
		}
		for operation, methods := range delta.EndpointsDiff.Modified {
			path := revisionOperationPath(delta.PathsDiff, after.Spec.Paths, operation)
			anchors := []string{operationAnchor(methods.Revision.OperationID, operation.Method, path)}
			start := len(report.Changes)
			for _, field := range []struct {
				name string
				diff *diff.ValueDiff
			}{
				{"description", methods.DescriptionDiff},
				{"summary", methods.SummaryDiff},
			} {
				if field.diff != nil {
					report.Changes = append(report.Changes, specdiff.Change{
						Code: "operation-" + field.name + "-changed", Summary: "Operation " + field.name + " changed",
						OperationAnchors: anchors,
						BaseLocation:     originFieldLocation(methods.Base.Origin, field.name),
						RevisionLocation: originFieldLocation(methods.Revision.Origin, field.name),
					})
				}
			}
			if len(report.Changes) == start && !checkedOperations[operation] {
				report.Changes = append(report.Changes, specdiff.Change{
					Code: "operation-modified", Summary: "Operation modified", OperationAnchors: anchors,
					BaseLocation: originLocation(methods.Base.Origin), RevisionLocation: originLocation(methods.Revision.Origin),
				})
			}
		}
	}
	if delta.InfoDiff != nil && delta.InfoDiff.DescriptionDiff != nil {
		report.Changes = append(report.Changes, specdiff.Change{
			Code: "contract-description-changed", Summary: "Contract description changed", OperationAnchors: []string{},
			BaseLocation:     originFieldLocation(delta.BaseInfo.Origin, "description"),
			RevisionLocation: originFieldLocation(delta.RevisionInfo.Origin, "description"),
		})
	}
	if len(report.Changes) == 0 {
		report.Changes = append(report.Changes, specdiff.Change{
			Code: "contract-modified", Summary: "Contract modified", OperationAnchors: []string{},
			BaseLocation: originLocation(before.Spec.Origin), RevisionLocation: originLocation(after.Spec.Origin),
		})
	}
	slices.SortFunc(report.RemovedOperations, func(a, b specdiff.RemovedOperation) int {
		return cmp.Or(cmp.Compare(a.Anchor, b.Anchor), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Path, b.Path))
	})
	slices.SortFunc(report.Changes, compareChanges)
	return report, nil
}

func revisionOperationPath(delta *diff.PathsDiff, paths *openapi3.Paths, operation diff.Endpoint) string {
	if delta == nil || paths.Value(operation.Path) != nil {
		return operation.Path
	}
	// A matched template can have a different parameter name in the revision.
	matched := delta.Modified[operation.Path]
	if matched == nil || matched.Revision.GetOperation(operation.Method) == nil {
		return operation.Path
	}
	var revisionPath string
	for path, item := range paths.Map() {
		if item == matched.Revision && (revisionPath == "" || path < revisionPath) {
			revisionPath = path
		}
	}
	return cmp.Or(revisionPath, operation.Path)
}

func operationAnchor(id, method, path string) string {
	if id != "" {
		return id
	}
	return strings.ToUpper(method) + " " + path
}

func originLocation(origin *openapi3.Origin) *specdiff.SourceLocation {
	if origin == nil || origin.Key == nil {
		return nil
	}
	return sourceLocation(origin.Key.File, origin.Key.Line, origin.Key.Column)
}

func originFieldLocation(origin *openapi3.Origin, name string) *specdiff.SourceLocation {
	if origin != nil {
		if field, ok := origin.Fields.Lookup(name); ok {
			return sourceLocation(field.File, field.Line, field.Column)
		}
	}
	return nil
}

func checkerLocation(source *checker.Source) *specdiff.SourceLocation {
	if source == nil {
		return nil
	}
	return sourceLocation(source.File, source.Line, source.Column)
}

func sourceLocation(file string, line, column int) *specdiff.SourceLocation {
	if decoded, err := url.PathUnescape(file); err == nil {
		file = decoded
	}
	if file != "" {
		file = filepath.Clean(filepath.FromSlash(file))
	}
	return &specdiff.SourceLocation{SpecFile: file, SpecLine: line, SpecColumn: column}
}

func compareChanges(a, b specdiff.Change) int {
	if a.Breaking != b.Breaking {
		if a.Breaking {
			return -1
		}
		return 1
	}
	return cmp.Or(
		slices.Compare(a.OperationAnchors, b.OperationAnchors),
		cmp.Compare(a.Code, b.Code),
		cmp.Compare(a.Summary, b.Summary),
		compareLocations(a.BaseLocation, b.BaseLocation),
		compareLocations(a.RevisionLocation, b.RevisionLocation),
	)
}

func compareLocations(a, b *specdiff.SourceLocation) int {
	switch {
	case a == b:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Or(cmp.Compare(a.SpecFile, b.SpecFile), cmp.Compare(a.SpecLine, b.SpecLine), cmp.Compare(a.SpecColumn, b.SpecColumn))
}
