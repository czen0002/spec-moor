package libopenapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/validation"
)

func TestCompiledContractValidatesAndLocatesOriginsConcurrently(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "schema.yaml", `type: object
properties:
  value:
    type: integer
`)
			path := writeFile(t, dir, "contract.yaml", "openapi: "+version+`
info: {title: Concurrent validation, version: '1'}
paths:
  /items:
    post:
      parameters:
        - {name: count, in: query, schema: {type: integer}}
      requestBody:
        content:
          application/json:
            schema: {$ref: 'schema.yaml'}
      responses:
        '200':
          description: Item
          content:
            application/json:
              schema: {$ref: 'schema.yaml'}
`)
			c, compiled, release, err := (libopenapi.Loader{}).Compile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			const invalid = `{"value":"not an integer"}`
			start := make(chan struct{})
			var workers sync.WaitGroup
			for range 16 {
				workers.Go(func() {
					<-start
					for range 8 {
						r := httptest.NewRequest(http.MethodPost, "/items?count=2", strings.NewReader(invalid))
						r.Header.Set("Content-Type", "application/json")
						match := c.MatchRequest(r.Method, r.URL.EscapedPath())
						if !checkConcurrentOrigin(t, compiled.ValidateRequest(match, r), "/value") {
							return
						}
						findings, err := compiled.ValidateResponse(match.Operation, http.StatusOK,
							http.Header{"Content-Type": {"application/json"}}, []byte(invalid))
						if err != nil {
							t.Errorf("ValidateResponse: %v", err)
							return
						}
						if !checkConcurrentOrigin(t, findings, "/value") {
							return
						}
					}
				})
			}
			close(start)
			workers.Wait()
		})
	}
}

func checkConcurrentOrigin(t *testing.T, findings []validation.Violation, pointer string) bool {
	t.Helper()
	if len(findings) != 1 {
		t.Errorf("findings = %+v, want one violation at %s", findings, pointer)
		return false
	}
	finding := findings[0]
	if finding.Pointer == nil || *finding.Pointer != pointer || finding.SpecFile != "schema.yaml" ||
		finding.SpecLine <= 0 || finding.SpecColumn <= 0 {
		var got string
		if finding.Pointer != nil {
			got = *finding.Pointer
		}
		t.Errorf("finding points to %q at %s:%d:%d, want coordinates in schema.yaml for %s",
			got, finding.SpecFile, finding.SpecLine, finding.SpecColumn, pointer)
		return false
	}
	return true
}
