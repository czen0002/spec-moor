package application

import (
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
)

// Service is the loaded configuration, Contract and resolved Operation overrides.
type Service struct {
	Config         config.Service
	Contract       *contract.Contract
	OperationModes map[string]config.ValidationMode
	Warnings       []string
	validator      validation.RequestValidator
	release        func()
}

func LoadService(startDir, configDir string) (*Service, error) {
	cfg, err := config.LoadService(startDir, configDir)
	if err != nil {
		return nil, err
	}
	c, validator, release, err := (libopenapi.Loader{}).Compile(cfg.Contract)
	if err != nil {
		return nil, err
	}
	service := &Service{
		Config:         cfg,
		Contract:       c,
		OperationModes: make(map[string]config.ValidationMode),
		validator:      validator,
		release:        release,
	}
	aliases := make(map[string]string)
	for _, key := range slices.Sorted(maps.Keys(cfg.Operations)) {
		op, ok := c.ResolveOperation(key)
		if !ok {
			service.Warnings = append(service.Warnings, fmt.Sprintf("unresolved Operation override %q", key))
			continue
		}
		anchor := op.Anchor()
		if previous, ok := aliases[anchor]; ok {
			service.Close()
			return nil, fmt.Errorf("Operation overrides %q and %q both resolve to %q", previous, key, anchor)
		}
		aliases[anchor] = key
		service.OperationModes[anchor] = cfg.Operations[key].ValidationMode
	}
	return service, nil
}

// ValidateRequest matches and validates the request before Rule matching. An
// empty CLI mode indicates that the CLI supplied no explicit override.
func (s *Service) ValidateRequest(request *http.Request, cliMode config.ValidationMode) validation.InboundResult {
	return validation.Inbound(s.Contract, s.validator, request, s.OperationModes, cliMode, s.Config.Validation)
}

// Close releases the compiled Contract after its users have drained.
func (s *Service) Close() {
	if s.release != nil {
		s.release()
	}
}
