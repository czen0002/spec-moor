package application_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/config"
)

func TestLoadServiceDiscoveryAndDefaults(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".specmoor")
	writeService(t, dir, "version: 1\ncontract: ../contract.yaml\n")
	start := filepath.Join(root, "nested", "working")
	if err := os.MkdirAll(start, 0o755); err != nil {
		t.Fatal(err)
	}
	service, err := application.LoadService(start, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	cfg := service.Config
	if cfg.Directory != dir || cfg.Contract != filepath.Join(root, "contract.yaml") {
		t.Fatalf("resolved Service configuration = %+v", cfg)
	}
	if cfg.Server.Host != "127.0.0.1" || cfg.Server.Port != 8080 ||
		cfg.Validation.Mode != config.Strict || cfg.Validation.Security != "presence" ||
		cfg.Generation.Seed != 0 || cfg.Generation.IgnoreExamples || cfg.Generation.MaxRetries != 3 ||
		cfg.History.MaxEntries != 10000 || !cfg.History.RedactSensitive || cfg.History.CaptureBodies {
		t.Errorf("Service defaults = %+v", cfg)
	}
	if op, ok := service.Contract.OperationByID("listMembers"); !ok || op.Path() != "/members" {
		t.Fatal("discovered Service did not load its Contract")
	}
}

func TestLoadServiceExplicitConfigPreservesZeroFalseAndResolvesOverrides(t *testing.T) {
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), "version: 2\n")
	writeService(t, filepath.Join(root, "custom"), `version: 1
name: member-service
contract: ../contract.yaml
server:
  port: 0
generation:
  ignoreExamples: false
  maxRetries: 0
  seed: 0
history:
  redactSensitive: false
  captureBodies: false
operations:
  "GET /members":
    validationMode: disabled
  missing:
    validationMode: warning
`)
	service, err := application.LoadService(root, "custom")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	cfg := service.Config
	if cfg.Name != "member-service" || cfg.Server.Port != 0 || cfg.Generation.MaxRetries != 0 ||
		cfg.Generation.IgnoreExamples || cfg.History.RedactSensitive || cfg.History.CaptureBodies {
		t.Errorf("explicit Service configuration = %+v", cfg)
	}
	op, _ := service.Contract.OperationByID("listMembers")
	if service.OperationModes[op.Anchor()] != config.Disabled {
		t.Errorf("resolved Operation modes = %v", service.OperationModes)
	}
	if !slices.Equal(service.Warnings, []string{`unresolved Operation override "missing"`}) {
		t.Errorf("Service warnings = %v", service.Warnings)
	}
}

func TestLoadServiceRejectsDuplicateOperationAliases(t *testing.T) {
	root := t.TempDir()
	writeService(t, filepath.Join(root, ".specmoor"), `version: 1
contract: ../contract.yaml
operations:
  listMembers:
    validationMode: warning
  "GET /members":
    validationMode: warning
`)
	_, err := application.LoadService(root, "")
	if err == nil || !strings.Contains(err.Error(), "listMembers") || !strings.Contains(err.Error(), "GET /members") {
		t.Fatalf("expected an error naming both Operation override keys, got %v", err)
	}
}

func TestLoadServiceRejectsInvalidConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name string
		yaml string
	}{
		{"version", "version: 2\ncontract: ../contract.yaml\n"},
		{"fractional version", "version: 1.9\ncontract: ../contract.yaml\n"},
		{"missing Contract", "version: 1\n"},
		{"port", "version: 1\ncontract: ../contract.yaml\nserver: {port: 65536}\n"},
		{"fractional port", "version: 1\ncontract: ../contract.yaml\nserver: {port: 65535.9}\n"},
		{"history limit", "version: 1\ncontract: ../contract.yaml\nhistory: {maxEntries: 0}\n"},
		{"fractional history limit", "version: 1\ncontract: ../contract.yaml\nhistory: {maxEntries: 1.9}\n"},
		{"generation retries", "version: 1\ncontract: ../contract.yaml\ngeneration: {maxRetries: 11}\n"},
		{"fractional generation retries", "version: 1\ncontract: ../contract.yaml\ngeneration: {maxRetries: 10.9}\n"},
		{"fractional generation seed", "version: 1\ncontract: ../contract.yaml\ngeneration: {seed: 1.9}\n"},
		{"security", "version: 1\ncontract: ../contract.yaml\nvalidation: {security: strict}\n"},
		{"mode", "version: 1\ncontract: ../contract.yaml\nvalidation: {mode: off}\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeService(t, filepath.Join(root, ".specmoor"), tt.yaml)
			if _, err := application.LoadService(root, ""); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}

func writeService(t *testing.T, dir, config string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "service.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	contract := []byte(`openapi: 3.1.0
info: {title: Members, version: '1'}
paths:
  /members:
    get:
      operationId: listMembers
      responses:
        '200': {description: OK}
`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "contract.yaml"), contract, 0o600); err != nil {
		t.Fatal(err)
	}
}
