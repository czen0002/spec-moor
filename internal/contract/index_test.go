package contract_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/contract"
)

func TestOperationDiscoveryMetadataIsImmutable(t *testing.T) {
	definition := contract.OperationDefinition{
		ID: "writeMember", Method: "PUT", Path: "/members/{id}",
		Security:          [][]contract.SecurityScheme{{{Type: "apiKey", In: "header", Name: "Member-Key"}}},
		RequestMediaTypes: []string{"application/json", "text/plain"},
		Responses:         []contract.ResponseDeclaration{{Key: "default"}, {Key: "200"}},
	}
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{definition})
	if err != nil {
		t.Fatal(err)
	}
	op, ok := c.ResolveOperation("writeMember")
	if !ok {
		t.Fatal("Operation missing")
	}
	definition.Security[0][0].Name = "changed definition"
	definition.RequestMediaTypes[0] = "changed definition"
	definition.Responses[0].Key = "changed definition"
	op.Security()[0][0].Name = "changed through Security"
	op.RequestMediaTypes()[0] = "changed through RequestMediaTypes"
	op.ResponseKeys()[0] = "changed through ResponseKeys"

	alias, ok := c.ResolveOperation("PUT /members/{id}")
	if !ok || alias != op {
		t.Fatal("method/path alias did not resolve to the same comparable Operation")
	}
	if got := alias.Security()[0][0].Name; got != "Member-Key" {
		t.Errorf("Security scheme name = %q", got)
	}
	if got := alias.RequestMediaTypes(); !slices.Equal(got, []string{"application/json", "text/plain"}) {
		t.Errorf("RequestMediaTypes = %v", got)
	}
	if got := alias.ResponseKeys(); !slices.Equal(got, []string{"200", "default"}) {
		t.Errorf("ResponseKeys = %v", got)
	}
}

func TestOperationIndex(t *testing.T) {
	for _, id := range []string{"", "readMember"} {
		c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{
			{ID: id, Method: "get", Path: "/members/{id}"},
		})
		if err != nil {
			t.Fatal(err)
		}
		op, ok := c.OperationByMethodPath("gEt", "/members/{id}")
		if !ok {
			t.Fatal("method and path did not resolve")
		}
		want := "GET /members/{id}"
		if id != "" {
			want = id
		}
		if op.Anchor() != want {
			t.Errorf("Anchor() = %q, want %q", op.Anchor(), want)
		}
		if alias, ok := c.ResolveOperation("GET /members/{id}"); !ok || alias != op {
			t.Error("method/path alias did not resolve to the same Operation")
		}
		if id != "" {
			if alias, ok := c.ResolveOperation(id); !ok || alias != op {
				t.Error("ID did not resolve to the same Operation")
			}
		}
		if _, ok := c.ResolveOperation("GET /missing"); ok {
			t.Error("unknown Operation resolved")
		}
	}
}

func TestOperationIndexRejectsInvalidIDs(t *testing.T) {
	for _, tt := range []struct {
		name  string
		id    string
		other string
	}{
		{name: "duplicate", id: "readMember", other: "readMember"},
		{name: "whitespace", id: "read\u00a0Member"},
		{name: "collision", id: "GET /other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{
				{ID: tt.id, Method: "GET", Path: "/members"},
				{ID: tt.other, Method: "GET", Path: "/other"},
			})
			if err == nil || !strings.Contains(err.Error(), "operationId") {
				t.Fatalf("expected an operationId error, got %v", err)
			}
		})
	}
}
