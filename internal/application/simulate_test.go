package application

import (
	"maps"
	"net/http"
	"path/filepath"
	"testing"
)

func TestOfflineSimulationStandalone(t *testing.T) {
	root := copyContractOwnershipExample(t, flightServiceExample)
	writeContractOwnershipFile(t, filepath.Join(root, ".specmoor", "rules", "broken.yaml"), "rules: [")
	before := contractOwnershipTree(t, root)
	in := Input{StartDir: root, ContractPath: filepath.Join(root, "openapi", "api.yaml")}
	msg := Message{Method: "POST", Path: "/bookings", Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"flight":"SM101"}`)}
	result, err := Simulate(in, msg, "")
	if err != nil || result.OperationAnchor != "createBooking" || result.Response.Status != 401 || result.RuleID != "" || result.Source != "error" {
		t.Fatalf("standalone = %+v, %v", result, err)
	}
	if _, err := Simulate(in, msg, "booking-confirmed"); err == nil {
		t.Fatal("standalone accepted a Rule override")
	}
	if _, err := Simulate(Input{StartDir: root}, msg, ""); err == nil {
		t.Fatal("Service ignored broken Rule file")
	}
	if !maps.Equal(before, contractOwnershipTree(t, root)) {
		t.Fatal("simulation changed Service files or created local state")
	}
}
