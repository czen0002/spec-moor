package contract_test

import (
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/contract"
)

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
