package spike

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/checker"
	"github.com/oasdiff/oasdiff/diff"
	"github.com/oasdiff/oasdiff/load"
	"github.com/pb33f/libopenapi"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

func TestSemanticDiff(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			before, _ := loadContract(t, version, "v1")
			after, _ := loadContract(t, version, "v2")
			report, err := libopenapi.CompareDocuments(before, after)
			if err != nil || report == nil || report.PathsChanges == nil {
				t.Fatalf("libopenapi CompareDocuments: %v", err)
			}
			pbPaths := map[string]bool{}
			for _, change := range report.PathsChanges.Changes {
				pbPaths[change.Property] = change.Breaking
				logChange(t, "libopenapi "+change.Property, change)
			}
			for _, path := range []string{"/listing", "/summary", "/legacy", "/directory", "/overview", "/health"} {
				wantBreaking := slices.Contains([]string{"/listing", "/summary", "/legacy"}, path)
				if breaking, found := pbPaths[path]; !found || breaking != wantBreaking {
					t.Errorf("libopenapi path %s present=%t breaking=%t want breaking=%t", path, found, breaking, wantBreaking)
				}
			}
			pathItemChanges := report.PathsChanges.PathItemsChanges
			componentChanges := report.ComponentsChanges.GetAllChanges()
			t.Logf("libopenapi modified path items=%d component changes=%d breaking=%d",
				len(pathItemChanges), len(componentChanges), report.TotalBreakingChanges())
			if len(pathItemChanges) != 0 || len(componentChanges) != 0 || report.TotalBreakingChanges() != 3 {
				t.Errorf("libopenapi cross-file diff behavior changed: %+v", report)
			}

			base := loadDiffContract(t, version, "v1")
			revision := loadDiffContract(t, version, "v2")
			delta, sources, err := diff.GetWithOperationsSourcesMap(diff.NewConfig(), base, revision)
			if err != nil || delta == nil || delta.PathsDiff == nil {
				t.Fatalf("oasdiff: %v", err)
			}
			paths := delta.PathsDiff
			if !sameStrings(paths.Added, []string{"/directory", "/health", "/overview"}) ||
				!sameStrings(paths.Deleted, []string{"/legacy", "/listing", "/summary"}) {
				t.Errorf("oasdiff path changes: +%v -%v", paths.Added, paths.Deleted)
			}
			logChange(t, "oasdiff PathsDiff", paths)
			member := paths.Modified["/members/{id}"].OperationsDiff.Modified["PUT"]
			request := member.RequestBodyDiff.ContentDiff.MediaTypeModified["application/json"].SchemaDiff
			responses := member.ResponsesDiff.Modified["200"].ContentDiff.MediaTypeModified["application/json"].SchemaDiff
			if !slices.Contains(request.RequiredDiff.Added, "region") ||
				!slices.Contains(responses.PropertiesDiff.Modified["status"].EnumDiff.Deleted, any("archived")) {
				t.Fatal("oasdiff missed required property or narrowed enum")
			}
			var impacted []string
			breaking := map[string]int{}
			for _, change := range checker.CheckBackwardCompatibility(checker.NewConfig(checker.GetAllChecks()), delta, sources) {
				logChange(t, "oasdiff "+change.GetId(), change)
				if change.IsBreaking() {
					breaking[change.GetId()]++
				}
				if change.GetId() == "response-property-type-changed" &&
					slices.Contains(change.GetArgs(), any("shared/value")) {
					if !change.IsBreaking() || change.GetBaseSource() == nil || change.GetRevisionSource() == nil {
						t.Errorf("shared schema change lacks breaking classification or sources: %+v", change)
					}
					impacted = append(impacted, change.GetOperationId())
				}
			}
			slices.Sort(impacted)
			t.Logf("oasdiff breaking shared schema affected Operations=%v", impacted)
			if !slices.Equal(impacted, []string{"readMirror", "updateMember"}) ||
				breaking["api-path-removed-without-deprecation"] != 3 ||
				breaking["response-property-type-changed"] != 3 ||
				breaking["new-required-request-property"] != 1 || len(breaking) != 3 {
				t.Errorf("unexpected oasdiff classification: %v, %v", impacted, breaking)
			}
		})
	}
}

func loadDiffContract(t *testing.T, version, revision string) *load.SpecInfo {
	t.Helper()
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	loader.IncludeOrigin = true
	spec, err := load.NewSpecInfo(loader, load.NewFileSource(contractPath(version, revision)))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func sameStrings(left, right []string) bool {
	left = slices.Clone(left)
	right = slices.Clone(right)
	slices.Sort(left)
	slices.Sort(right)
	return slices.Equal(left, right)
}

func logChange(t *testing.T, label string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s", label, data)
}

// shortcut: the fixture has unique operationIds, validate uniqueness when building production snapshots.
func anchors(model *v3.Document) map[string]string {
	result := map[string]string{}
	for path, item := range model.Paths.PathItems.FromOldest() {
		for method, op := range item.GetOperations().FromOldest() {
			location := strings.ToUpper(method) + " " + path
			key := op.OperationId
			if key == "" {
				key = location
			}
			result[key] = location
		}
	}
	return result
}

func TestReconciliation(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			before, oldModel := loadContract(t, version, "v1")
			after, newModel := loadContract(t, version, "v2")
			oldValidator := newValidator(t, before)
			newValidator := newValidator(t, after)
			oldAnchors, newAnchors := anchors(oldModel), anchors(newModel)
			for _, rule := range []struct {
				anchor, oldLocation, newLocation, payload string
				validAfter                                bool
			}{
				{"listMembers", "GET /listing", "GET /directory", `"members"`, true},
				{"readLegacy", "GET /legacy", "", `"legacy"`, false},
				{"GET /summary", "GET /summary", "", `"summary"`, false},
				{"readMirror", "GET /mirror", "GET /mirror", `{"shared":{"value":"gold"}}`, false},
				{"updateMember", "PUT /members/{id}", "PUT /members/{id}", outbound, false},
			} {
				if oldAnchors[rule.anchor] != rule.oldLocation || newAnchors[rule.anchor] != rule.newLocation {
					t.Fatalf("Rule %s resolved to %q -> %q", rule.anchor, oldAnchors[rule.anchor], newAnchors[rule.anchor])
				}
				makeRequest := func(location string) (string, string) {
					method, path, _ := strings.Cut(location, " ")
					return method, strings.ReplaceAll(path, "{id}", "7")
				}
				method, path := makeRequest(rule.oldLocation)
				if ok, errs := oldValidator.ValidateHttpResponse(httptest.NewRequest(method, path, nil), response(200, rule.payload)); !ok {
					t.Fatalf("baseline Rule %s payload: %v", rule.anchor, errs)
				}
				if rule.newLocation == "" {
					t.Logf("Orphaned Rule %q formerly bound to %s", rule.anchor, rule.oldLocation)
					continue
				}
				method, path = makeRequest(rule.newLocation)
				ok, errs := newValidator.ValidateHttpResponse(httptest.NewRequest(method, path, nil), response(200, rule.payload))
				checkVerdict(t, ok, rule.validAfter, errs)
				t.Logf("Rule %q resolves to %s payload valid=%t", rule.anchor, rule.newLocation, ok)
			}
		})
	}
}
