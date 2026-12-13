package contract_test

import (
	"slices"
	"testing"

	"github.com/czen/specmoor/internal/contract"
)

func TestSelectOperationResponse(t *testing.T) {
	for _, tc := range []struct {
		name            string
		keys            []string
		rule, preferred int
		status          int
		declaration     string
	}{
		{name: "Rule wins and can be undeclared", keys: []string{"200", "2XX"}, rule: 418, preferred: 200, status: 418},
		{name: "Rule exact wins over range", keys: []string{"2XX", "202"}, rule: 202, status: 202, declaration: "202"},
		{name: "preferred exact", keys: []string{"200", "404"}, preferred: 404, status: 404, declaration: "404"},
		{name: "preferred range", keys: []string{"200", "4XX", "default"}, preferred: 418, status: 418, declaration: "4XX"},
		{name: "default does not make preference applicable", keys: []string{"204", "202", "2XX", "default"}, preferred: 418, status: 202, declaration: "202"},
		{name: "range wins over default and concrete non-success", keys: []string{"default", "302", "2XX"}, status: 200, declaration: "2XX"},
		{name: "default wins over non-success", keys: []string{"default", "302"}, status: 200, declaration: "default"},
		{name: "Rule falls back to default with original wire status", keys: []string{"default", "200"}, rule: 503, status: 503, declaration: "default"},
		{name: "lowest remaining concrete", keys: []string{"404", "302", "5XX"}, status: 302, declaration: "302"},
		{name: "only an inapplicable range", keys: []string{"4XX"}},
		{name: "no declaration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var declarations []contract.ResponseDeclaration
			for _, key := range tc.keys {
				declarations = append(declarations, contract.ResponseDeclaration{
					Key: key, MediaTypes: []string{"text/" + key, "application/json"},
				})
			}
			c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{
				{ID: "readMember", Method: "GET", Path: "/member", Responses: declarations},
			})
			if err != nil {
				t.Fatal(err)
			}
			op, _ := c.ResolveOperation("readMember")
			got, ok := op.SelectResponse(tc.rule, tc.preferred)
			if ok != (tc.status != 0) || got.Status != tc.status || got.Declaration.Key != tc.declaration {
				t.Fatalf("SelectResponse(%d, %d) = %+v, %t, want status %d with declaration %q",
					tc.rule, tc.preferred, got, ok, tc.status, tc.declaration)
			}
			if tc.declaration == "" {
				return
			}
			wantMedia := []string{"text/" + tc.declaration, "application/json"}
			if !slices.Equal(got.Declaration.MediaTypes, wantMedia) {
				t.Fatalf("declared media = %v, want %v", got.Declaration.MediaTypes, wantMedia)
			}
			got.Declaration.MediaTypes[0] = "mutated"
			declarations[0].MediaTypes[0] = "also mutated"
			if again := op.ResponseDeclaration(tc.status); !slices.Equal(again.MediaTypes, wantMedia) {
				t.Fatalf("response discovery changed the Contract: %+v", again)
			}
		})
	}
}
