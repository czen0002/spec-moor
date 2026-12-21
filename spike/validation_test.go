package spike

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"github.com/pb33f/libopenapi-validator/config"
	validation "github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

var versions = []string{"3.0.3", "3.1.0"}

func contractPath(version, revision string) string {
	return filepath.Join("testdata", version, revision, "contract.yaml")
}

func loadContract(t testing.TB, version, revision string) (libopenapi.Document, *v3.Document) {
	t.Helper()
	path, err := filepath.Abs(contractPath(version, revision))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := datamodel.NewDocumentConfiguration()
	cfg.BasePath = filepath.Dir(path)
	cfg.SpecFilePath = path
	cfg.FileFilter = []string{"contract.yaml", "parameters.yaml", "responses.yaml", "schemas.json"}
	doc, err := libopenapi.NewDocumentWithConfiguration(data, cfg)
	if err != nil {
		t.Fatal(err)
	}
	model, err := doc.BuildV3Model()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(doc.Release)
	return doc, &model.Model
}

func newValidator(t testing.TB, doc libopenapi.Document, opts ...config.Option) validator.Validator {
	t.Helper()
	v, errs := validator.NewValidator(doc, append([]config.Option{config.WithFormatAssertions()}, opts...)...)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	t.Cleanup(v.Release)
	return v
}

const (
	traceID  = "7da8c594-6990-464c-acc5-708d0c30d878"
	inbound  = `{"label":"ID-123","status":"active","note":null,"secret":"secret"}`
	outbound = `{"display":"Ada","status":"active","shared":{"value":"gold"},"auditID":"` + traceID + `"}`
)

func memberRequest(body string) *http.Request {
	req := httptest.NewRequest("PUT", "/members/7?tags=red&tags=blue", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Trace", traceID)
	req.Header.Set("Authorization", "Bearer test-value")
	req.Header.Set("X-API-Key", "test-key")
	req.AddCookie(&http.Cookie{Name: "session", Value: "S-123"})
	return req
}

func response(code int, body string) *http.Response {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(code)
	rec.Body.WriteString(body)
	return rec.Result()
}

// shortcut: covers the fixture's two header schemes, extend for additional credential locations.
func fixturePresence(_ context.Context, in *config.AuthenticationInput) error {
	switch in.SecuritySchemeName {
	case "bearerAuth":
		scheme, token, _ := strings.Cut(in.Request.Header.Get("Authorization"), " ")
		if strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(token) != "" {
			return nil
		}
	case "apiKey":
		if strings.TrimSpace(in.Request.Header.Get("X-API-Key")) != "" {
			return nil
		}
	}
	return fmt.Errorf("missing credential for %s", in.SecuritySchemeName)
}

func TestValidation(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			doc, _ := loadContract(t, version, "v1")
			v := newValidator(t, doc)
			strict := newValidator(t, doc, config.WithStrictMode(), config.WithStrictRejectReadOnly(), config.WithStrictRejectWriteOnly())
			presence := newValidator(t, doc, config.WithAuthenticationFunc(fixturePresence))
			securityOff := newValidator(t, doc, config.WithoutSecurityValidation())
			for _, c := range []struct {
				name   string
				body   string
				mutate func(*http.Request)
				want   bool
			}{
				{"valid-null", inbound, nil, true},
				{"required", strings.Replace(inbound, `"label":"ID-123",`, "", 1), nil, false},
				{"type", strings.Replace(inbound, `"ID-123"`, "12", 1), nil, false},
				{"enum", strings.Replace(inbound, "active", "other", 1), nil, false},
				{"pattern", strings.Replace(inbound, "ID-123", "XX-123", 1), nil, false},
				{"path", inbound, func(r *http.Request) { r.URL.Path = "/members/no" }, false},
				{"query", inbound, func(r *http.Request) { r.URL.RawQuery = "tags=red&tags=green" }, false},
				{"header", inbound, func(r *http.Request) { r.Header.Set("X-Trace", "bad-uuid") }, false},
				{"cookie", inbound, func(r *http.Request) { r.Header.Set("Cookie", "session=bad") }, false},
				{"without-writeOnly-required", strings.Replace(inbound, `,"secret":"secret"`, "", 1), nil, false},
				{"with-readOnly", strings.Replace(inbound, "{", `{"auditID":"`+traceID+`",`, 1), nil, true},
				{"unsupported-content-type", inbound, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, false},
				{"unsupported-accept", inbound, func(r *http.Request) { r.Header.Set("Accept", "application/xml") }, true},
				{"missing-bearer", inbound, func(r *http.Request) { r.Header.Del("Authorization") }, false},
				{"missing-api-key", inbound, func(r *http.Request) { r.Header.Del("X-API-Key") }, false},
			} {
				t.Run("request/"+c.name, func(t *testing.T) {
					req := memberRequest(c.body)
					if c.mutate != nil {
						c.mutate(req)
					}
					ok, errs := v.ValidateHttpRequest(req)
					checkVerdict(t, ok, c.want, errs)
					logViolations(t, errs)
					switch c.name {
					case "valid-null", "missing-bearer", "missing-api-key":
						ok, errs = presence.ValidateHttpRequest(req)
						checkVerdict(t, ok, c.name == "valid-null", errs)
						logViolations(t, errs)
						ok, errs = securityOff.ValidateHttpRequest(req)
						checkVerdict(t, ok, true, errs)
					case "with-readOnly":
						ok, errs = strict.ValidateHttpRequest(req)
						checkVerdict(t, ok, false, errs)
						logViolations(t, errs)
					}
				})
			}
			for _, c := range []struct {
				name string
				body string
				code int
				want bool
			}{
				{"valid", outbound, 200, true},
				{"type", strings.Replace(outbound, `"Ada"`, "12", 1), 200, false},
				{"required", strings.Replace(outbound, `"display":"Ada",`, "", 1), 200, false},
				{"undeclared-status", outbound, 201, false},
				{"without-readOnly-required", strings.Replace(outbound, `,"auditID":"`+traceID+`"`, "", 1), 200, false},
				{"with-writeOnly", strings.Replace(outbound, "{", `{"secret":"secret",`, 1), 200, true},
			} {
				t.Run("response/"+c.name, func(t *testing.T) {
					ok, errs := v.ValidateHttpResponse(memberRequest(inbound), response(c.code, c.body))
					checkVerdict(t, ok, c.want, errs)
					logViolations(t, errs)
					if c.name == "type" {
						checkTypeLocation(t, doc, version, errs)
					}
					if c.name == "with-writeOnly" {
						ok, errs = strict.ValidateHttpResponse(memberRequest(inbound), response(c.code, c.body))
						checkVerdict(t, ok, false, errs)
						logViolations(t, errs)
					}
				})
			}
			for _, c := range []struct{ name, valid, invalid string }{
				{"Node", `{"name":"root","children":[{"name":"leaf"}]}`, `{"name":"root","children":[{"name":3}]}`},
				{"Bounds", "3", "2"},
				{"Length", `"good"`, `"no"`},
				{"Items", `["active","draft"]`, `["active"]`},
				{"Nullable", "null", "3"},
				{"OneOf", "3", "true"},
				{"Discriminator", `{"kind":"dog","trained":true}`, `{"kind":"dog","whiskers":2}`},
				{"AnyOf", `{"handle":"ID-023"}`, `{}`},
				{"AllOf", `{"project":"ID-023","count":3}`, `{"project":"ID-023"}`},
				{"Formats", `{"email":"a@example.org","uuid":"` + traceID + `","createdAt":"2026-01-01T00:00:00Z"}`, `{"email":"bad","uuid":"bad","createdAt":"bad"}`},
			} {
				t.Run("schema/"+c.name, func(t *testing.T) {
					req := httptest.NewRequest("GET", "/samples/"+c.name, nil)
					ok, errs := v.ValidateHttpResponse(req, response(200, c.valid))
					checkVerdict(t, ok, true, errs)
					ok, errs = v.ValidateHttpResponse(req, response(200, c.invalid))
					checkVerdict(t, ok, false, errs)
					logViolations(t, errs)
				})
			}
		})
	}
}

func checkVerdict(t *testing.T, ok, want bool, errs []*validation.ValidationError) {
	t.Helper()
	if ok != want || ok != (len(errs) == 0) {
		t.Errorf("accepted=%t, want %t, errors=%v", ok, want, errs)
	}
}

func logViolations(t *testing.T, errs []*validation.ValidationError) {
	t.Helper()
	for _, violation := range errs {
		data, err := json.Marshal(violation)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s", data)
	}
}

func checkTypeLocation(t *testing.T, doc libopenapi.Document, version string, errs []*validation.ValidationError) {
	t.Helper()
	if len(errs) != 1 || len(errs[0].SchemaValidationErrors) != 1 {
		t.Fatalf("unexpected type-error structure: %v", errs)
	}
	violation := errs[0]
	failure := violation.SchemaValidationErrors[0]
	if !reflect.DeepEqual(failure.InstancePath, []string{"display"}) || failure.FieldPath != "$.display" {
		t.Errorf("type error lacks instance location: %+v", failure)
	}
	native := failure.OriginalJsonSchemaError
	if native == nil || !strings.HasSuffix(native.SchemaURL, "/"+version+"/v1/schemas.json#/Member") {
		t.Fatalf("expected source URI for external Member schema: %v", native)
	}
	if violation.SpecPath != "/members/{id}" || failure.KeywordLocation != "/properties/display/type" {
		t.Errorf("unexpected Operation or keyword fields: %s %s", violation.SpecPath, failure.KeywordLocation)
	}
	member, ok := violation.Context.(*base.Schema)
	if !ok {
		t.Fatalf("expected schema context, got %T", violation.Context)
	}
	typeNode := member.Properties.GetOrZero("display").Schema().GoLow().Type.ValueNode
	origin := doc.GetRolodex().FindNodeOrigin(typeNode)
	if origin == nil || filepath.Base(origin.AbsoluteLocation) != "schemas.json" {
		t.Fatalf("cannot resolve external source from schema node: %+v", origin)
	}
	t.Logf("response keyword source=%s:%d:%d", filepath.Base(origin.AbsoluteLocation), typeNode.Line, typeNode.Column)
	t.Logf("schemaURL=%q keyword=%T context=%T fieldContext=%T", native.SchemaURL, native.ErrorKind, violation.Context, failure.Context)
}

func BenchmarkContract(b *testing.B) {
	b.Run("cold-parse-index-3.1", func(b *testing.B) {
		for b.Loop() {
			data, err := os.ReadFile(contractPath("3.1.0", "v1"))
			if err != nil {
				b.Fatal(err)
			}
			cfg := datamodel.NewDocumentConfiguration()
			cfg.BasePath = filepath.Dir(contractPath("3.1.0", "v1"))
			cfg.SpecFilePath = "contract.yaml"
			doc, err := libopenapi.NewDocumentWithConfiguration(data, cfg)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := doc.BuildV3Model(); err != nil {
				b.Fatal(err)
			}
			doc.Release()
		}
	})
	b.Run("warm-request-3.1", func(b *testing.B) {
		doc, _ := loadContract(b, "3.1.0", "v1")
		v := newValidator(b, doc)
		for b.Loop() {
			if ok, errs := v.ValidateHttpRequest(memberRequest(inbound)); !ok {
				b.Fatal(errs)
			}
		}
	})
}
