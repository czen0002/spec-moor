// Package oasdiff compares captured Contracts with the pinned diff engine.
package oasdiff

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/checker"
	"github.com/oasdiff/oasdiff/checker/localizations"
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
	baseNodes, revisionNodes := newSourceNodes(base), newSourceNodes(revision)
	enrichSchemaOrigins(delta, baseNodes, revisionNodes)
	english := localizations.New(localizations.LangDefault, localizations.LangDefault)
	terms := strings.NewReplacer("endpoint", "Operation", "Endpoint", "Operation",
		"API path removed", "Operation removed", "API removed", "Operation removed", "API operation id", "Operation ID")
	localize := func(id string, args ...any) string {
		key := "messages." + id
		pattern := english.Get(key)
		if pattern == key {
			return id
		}
		return fmt.Sprintf(terms.Replace(pattern), args...)
	}
	checkedOperations := make(map[diff.Endpoint][]int)
	findings := checker.CheckBackwardCompatibilityUntilLevel(checker.NewConfig(checker.GetAllChecks()), delta, sources, checker.INFO)
	checkedContract := make([]int, len(findings))
	var baseSecurity, revisionSecurity map[string][]string
	for i, finding := range findings {
		checkedContract[i] = i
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
			checkedOperations[operation] = append(checkedOperations[operation], len(report.Changes))
			path := revisionOperationPath(delta.PathsDiff, after.Spec.Paths, operation)
			change.OperationAnchors = append(change.OperationAnchors, contract.OperationAnchor(finding.GetOperationId(), method, path))
			change.BaseOperationAnchors = operationAnchors(before.Spec.Paths.Value(operation.Path), method, operation.Path)
			change.RevisionOperationAnchors = operationAnchors(after.Spec.Paths.Value(path), method, path)
		} else if component, ok := finding.(checker.ComponentChange); ok && component.Component == checker.ComponentSecuritySchemes && len(component.Args) > 0 {
			if scheme, ok := component.Args[0].(string); ok {
				if baseSecurity == nil {
					baseSecurity = securitySchemeAnchors(before.Spec)
					revisionSecurity = securitySchemeAnchors(after.Spec)
				}
				change.BaseOperationAnchors = baseSecurity[scheme]
				change.RevisionOperationAnchors = revisionSecurity[scheme]
				if len(change.BaseOperationAnchors)+len(change.RevisionOperationAnchors) > 0 {
					change.OperationAnchors = sharedAnchors(change.BaseOperationAnchors, change.RevisionOperationAnchors)
				}
			}
		}
		if change.Breaking {
			report.BreakingCount++
		}
		report.Changes = append(report.Changes, change)
	}
	modified := make(diff.ModifiedEndpoints)
	if delta.EndpointsDiff != nil {
		maps.Copy(modified, delta.EndpointsDiff.Modified)
		for _, operation := range delta.EndpointsDiff.Deleted {
			removed := before.Spec.Paths.Value(operation.Path).GetOperation(operation.Method)
			anchor := contract.OperationAnchor(removed.OperationID, operation.Method, operation.Path)
			report.RemovedOperations = append(report.RemovedOperations, specdiff.RemovedOperation{
				Anchor: anchor, Method: operation.Method, Path: operation.Path,
			})
			if len(checkedOperations[operation]) == 0 {
				report.Changes = append(report.Changes, specdiff.Change{
					Code: "operation-removed", Summary: "Operation removed",
					OperationAnchors: []string{anchor}, BaseOperationAnchors: []string{anchor},
					BaseLocation: originLocation(removed.Origin),
				})
			}
		}
	}
	// Compare each Operation's effective parameters, including path-level parameters it inherits.
	if delta.ParametersContext != nil {
		for _, parameters := range delta.ParametersContext.Operations {
			if parameters.Webhook {
				continue
			}
			operation := diff.Endpoint{Method: parameters.Method, Path: parameters.Path}
			methods := diff.MethodDiff{Base: parameters.Base, Revision: parameters.Revision}
			if original := modified[operation]; original != nil {
				methods = *original
			}
			methods.ParametersDiff = parameters.ParametersDiff
			modified[operation] = &methods
		}
	}
	for operation, methods := range modified {
		path := revisionOperationPath(delta.PathsDiff, after.Spec.Paths, operation)
		baseAnchors := []string{contract.OperationAnchor(methods.Base.OperationID, operation.Method, operation.Path)}
		revisionAnchors := []string{contract.OperationAnchor(methods.Revision.OperationID, operation.Method, path)}
		start := len(report.Changes)
		changes := structuralChanges{report: &report, anchors: revisionAnchors, baseAnchors: baseAnchors, revisionAnchors: revisionAnchors,
			findingIndexes: checkedOperations[operation], checkerFindings: findings,
			baseNodes: baseNodes, revisionNodes: revisionNodes}
		changes.appendStructural(methods)
		if len(report.Changes) == start && len(checkedOperations[operation]) == 0 {
			report.Changes = append(report.Changes, specdiff.Change{
				Code: "operation-modified", Summary: "Operation modified", OperationAnchors: revisionAnchors,
				BaseOperationAnchors: baseAnchors, RevisionOperationAnchors: revisionAnchors,
				BaseLocation: originLocation(methods.Base.Origin), RevisionLocation: originLocation(methods.Revision.Origin),
			})
		}
	}
	changes := structuralChanges{report: &report, anchors: []string{}, findingIndexes: checkedContract,
		baseNodes: baseNodes, revisionNodes: revisionNodes}
	if paths := delta.PathsDiff; paths != nil {
		for _, path := range paths.Added {
			if item := paths.Revision.Value(path); len(item.Operations()) == 0 {
				changes.add("path-added", fmt.Sprintf("Path %q added", path), nil, originLocation(item.Origin))
			}
		}
		for _, path := range paths.Deleted {
			if item := paths.Base.Value(path); len(item.Operations()) == 0 {
				changes.add("path-removed", fmt.Sprintf("Path %q removed", path), originLocation(item.Origin), nil)
			}
		}
		for path, item := range paths.Modified {
			pathChanges := changes
			pathChanges.revisionAnchors = make([]string, 0, len(item.Revision.Operations()))
			for method, operation := range item.Revision.Operations() {
				revisionPath := revisionOperationPath(paths, after.Spec.Paths, diff.Endpoint{Method: method, Path: path})
				pathChanges.revisionAnchors = append(pathChanges.revisionAnchors, contract.OperationAnchor(operation.OperationID, method, revisionPath))
			}
			for method, operation := range item.Base.Operations() {
				pathChanges.baseAnchors = append(pathChanges.baseAnchors, contract.OperationAnchor(operation.OperationID, method, path))
			}
			pathChanges.baseAnchors = sortedAnchors(pathChanges.baseAnchors)
			pathChanges.revisionAnchors = sortedAnchors(pathChanges.revisionAnchors)
			pathChanges.anchors = sharedAnchors(pathChanges.baseAnchors, pathChanges.revisionAnchors)
			pathChanges.appendFieldChanges(item, "Path", item.Base.Origin, item.Revision.Origin)
		}
	}
	changes.appendContract(delta, before.Spec, after.Spec)
	if len(report.Changes) == 0 {
		report.Changes = append(report.Changes, specdiff.Change{
			Code: "contract-modified", Summary: "Contract modified", OperationAnchors: []string{},
			BaseLocation: originLocation(before.Spec.Origin), RevisionLocation: originLocation(after.Spec.Origin),
		})
	}
	for i := range report.Changes {
		change := &report.Changes[i]
		change.BaseLocation = remapPosition(base, change.BaseLocation)
		change.RevisionLocation = remapPosition(revision, change.RevisionLocation)
	}
	slices.SortFunc(report.RemovedOperations, func(a, b specdiff.RemovedOperation) int {
		return cmp.Or(cmp.Compare(a.Anchor, b.Anchor), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Path, b.Path))
	})
	// Repeated references can yield identical structural rows for one Operation.
	structural := report.Changes[len(findings):]
	slices.SortFunc(structural, compareChanges)
	unique := structural[:0]
	for _, change := range structural {
		if len(unique) > 0 && compareChanges(unique[len(unique)-1], change) == 0 {
			previous := &unique[len(unique)-1]
			previous.BaseOperationAnchors = sharedAnchors(previous.BaseOperationAnchors, change.BaseOperationAnchors)
			previous.RevisionOperationAnchors = sharedAnchors(previous.RevisionOperationAnchors, change.RevisionOperationAnchors)
			continue
		}
		unique = append(unique, change)
	}
	report.Changes = report.Changes[:len(findings)+len(unique)]
	slices.SortFunc(report.Changes, compareChanges)
	return report, nil
}

func securitySchemeAnchors(spec *openapi3.T) map[string][]string {
	anchors := make(map[string][]string)
	if spec.Components == nil {
		return anchors
	}
	for path, item := range spec.Paths.Map() {
		for method, operation := range item.Operations() {
			requirements := spec.Security
			if operation.Security != nil {
				requirements = *operation.Security
			}
			for _, requirement := range requirements {
				for scheme := range requirement {
					if spec.Components.SecuritySchemes[scheme] != nil {
						anchors[scheme] = append(anchors[scheme], contract.OperationAnchor(operation.OperationID, method, path))
					}
				}
			}
		}
	}
	for scheme, operations := range anchors {
		anchors[scheme] = sortedAnchors(operations)
	}
	return anchors
}

func sharedAnchors(base, revision []string) []string {
	if len(base) == 0 {
		return revision
	}
	if len(revision) == 0 {
		return base
	}
	return sortedAnchors(slices.Concat(base, revision))
}

func sortedAnchors(anchors []string) []string {
	slices.Sort(anchors)
	return slices.Compact(anchors)
}

func operationAnchors(item *openapi3.PathItem, method, path string) []string {
	if item != nil {
		if operation := item.GetOperation(method); operation != nil {
			return []string{contract.OperationAnchor(operation.OperationID, method, path)}
		}
	}
	return nil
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

func remapPosition(bundle contract.SourceBundle, location *specdiff.SourceLocation) *specdiff.SourceLocation {
	if location == nil {
		return nil
	}
	original := bundle.OriginalPosition(location.SpecFile, contract.SourcePosition{
		Line: location.SpecLine, Column: location.SpecColumn,
	})
	return &specdiff.SourceLocation{SpecFile: location.SpecFile, SpecLine: original.Line, SpecColumn: original.Column}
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
