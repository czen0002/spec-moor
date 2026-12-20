package application

import (
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/rules"
	"github.com/czen/specmoor/internal/validation"
)

// Service is the loaded configuration, Contract, compiled Rules and Operation overrides.
type Service struct {
	Config         config.Service
	Contract       *contract.Contract
	OperationModes map[string]config.ValidationMode
	Warnings       []string
	validator      validation.Validator
	generator      generator.Generator
	ruleEngine     *rules.Engine
	release        func()
}

type compileContract func(string, *inputs.Capture) (*contract.Contract, libopenapi.CompiledContract, func(), error)

func LoadService(startDir, configDir string) (*Service, error) {
	cfg, err := config.LoadService(startDir, configDir)
	if err != nil {
		return nil, err
	}
	return compileService(cfg, (libopenapi.Loader{}).CompileInputs, nil)
}

func compileService(cfg config.Service, compile compileContract, capture *inputs.Capture) (*Service, error) {
	c, validator, release, err := compile(cfg.Contract, capture)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	service := &Service{
		Config:         cfg,
		Contract:       c,
		OperationModes: make(map[string]config.ValidationMode),
		validator:      validator,
		generator:      generator.New(cfg.Generation, validator, validator),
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
	service.ruleEngine, err = rules.LoadInputs(cfg.Directory, c, capture)
	if err != nil {
		service.Close()
		return nil, err
	}
	service.Warnings = append(service.Warnings, service.ruleEngine.Warnings()...)
	return service, nil
}

// ValidateRequest matches and validates the request before Rule matching. An
// empty CLI mode indicates that the CLI supplied no explicit override.
func (s *Service) ValidateRequest(request *http.Request, cliMode config.ValidationMode) validation.InboundResult {
	return validation.Inbound(s.Contract, s.validator, request, s.OperationModes, cliMode, s.Config.Validation)
}

// NegotiateResponse applies the same inbound mode as request validation.
func (s *Service) NegotiateResponse(op *contract.Operation, selection contract.ResponseSelection, accept []string, cliMode config.ValidationMode, rule *validation.RuleRepresentation) validation.RepresentationResult {
	mode := validation.EffectiveMode(s.OperationModes[op.Anchor()], cliMode, s.Config.Validation.Mode)
	return validation.NegotiateResponse(op, selection, accept, mode, rule)
}

// CheckResponse applies outbound enforcement for a Rule or example response.
// An empty Rule or CLI mode leaves the corresponding override unspecified.
func (s *Service) CheckResponse(op *contract.Operation, status int, headers http.Header, body []byte, cliMode, ruleMode config.ValidationMode) validation.OutboundResult {
	var operationMode config.ValidationMode
	if op != nil {
		operationMode = s.OperationModes[op.Anchor()]
	}
	mode := validation.EffectiveMode(ruleMode, operationMode, cliMode, s.Config.Validation.Mode)
	return validation.Outbound(s.validator, op, status, headers, body, mode)
}

// ValidateResponse is the shared wire response validation port for the loaded Contract.
func (s *Service) ValidateResponse(op *contract.Operation, status int, headers http.Header, body []byte) ([]validation.Violation, error) {
	return s.validator.ValidateResponse(op, status, headers, body)
}

// Close releases the compiled Contract after its users have drained.
func (s *Service) Close() {
	if s.release != nil {
		s.release()
	}
}
