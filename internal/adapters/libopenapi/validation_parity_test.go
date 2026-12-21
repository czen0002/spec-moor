package libopenapi_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
)

const migratedMemberBody = `{"label":"ID-123","status":"active","note":null,"secret":"secret"}`
const migratedMemberTrace = "7da8c594-6990-464c-acc5-708d0c30d878"

func validateMigratedMemberRequest(t testing.TB, c *contract.Contract, validator validation.RequestValidator, body string) []validation.Violation {
	request := httptest.NewRequest(http.MethodPut, "/members/7?tags=red&tags=blue", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Trace", migratedMemberTrace)
	request.Header.Set("Authorization", "Bearer test-value")
	request.Header.Set("X-API-Key", "test-key")
	request.AddCookie(&http.Cookie{Name: "session", Value: "S-123"})
	match := c.MatchRequest(request.Method, request.URL.EscapedPath())
	if match.Operation == nil {
		t.Helper()
		t.Fatal("missing updateMember Operation")
	}
	return validator.ValidateRequest(match, request)
}

func TestMigratedRequestSchemaCanReferenceTheRootContract(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			path := filepath.Join("../../../testdata/contracts", version, "v1", "contract.yaml")
			c, validator, release, err := (libopenapi.Loader{}).Compile(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)

			for _, test := range []struct{ name, body, pointer string }{
				{"allows null and omitted readOnly", migratedMemberBody, ""},
				{"rejects non-null non-string note", strings.Replace(migratedMemberBody, "null", "true", 1), "/note"},
				{"rejects readOnly property", strings.TrimSuffix(migratedMemberBody, "}") + `,"auditID":"` + migratedMemberTrace + `"}`, "/auditID"},
			} {
				t.Run(test.name, func(t *testing.T) {
					findings := validateMigratedMemberRequest(t, c, validator, test.body)
					if test.pointer == "" {
						if len(findings) != 0 {
							t.Fatalf("valid request produced Contract Violations: %+v", findings)
						}
						return
					}
					if len(findings) != 1 || findings[0].Kind != validation.BodyViolation ||
						findings[0].Pointer == nil || *findings[0].Pointer != test.pointer {
						t.Fatalf("expected one body Contract Violation at %s, got %+v", test.pointer, findings)
					}
				})
			}
		})
	}
}
