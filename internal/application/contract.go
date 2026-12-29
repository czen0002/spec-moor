package application

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/validation"
)

// Input selects a standalone Contract or a configured Service.
type Input struct {
	StartDir     string
	ConfigDir    string
	ContractPath string
}

// compiledContract owns one Contract revision and its validator and generator.
type compiledContract struct {
	Config         config.Service
	Contract       *contract.Contract
	OperationModes map[string]config.ValidationMode
	Warnings       []string
	validator      validation.Validator
	generator      generator.Generator
	release        func()
	releaseOnce    sync.Once
}

type compileContract func(string, *inputs.Capture) (*contract.Contract, libopenapi.CompiledContract, func(), error)

func resolveInput(in Input) (config.Service, error) {
	if in.ContractPath == "" {
		return config.LoadService(in.StartDir, in.ConfigDir)
	}
	if in.ConfigDir != "" {
		return config.Service{}, errors.New("Contract path and Service configuration directory cannot be used together")
	}
	cfg := config.DefaultService()
	cfg.Contract = in.ContractPath
	return cfg, nil
}

func openContract(in Input) (*compiledContract, error) {
	cfg, err := resolveInput(in)
	if err != nil {
		return nil, err
	}
	return compileCapabilities(cfg, (libopenapi.Loader{}).CompileInputs, nil)
}

func openSelectedContract(dir *inputs.ServiceDirectory, capture *inputs.Capture) (*compiledContract, error) {
	cfg, err := config.LoadSelectedService(dir, capture)
	if err != nil {
		return nil, err
	}
	return compileCapabilities(cfg, (libopenapi.Loader{}).CompileInputs, capture)
}

func compileCapabilities(cfg config.Service, compile compileContract, capture *inputs.Capture) (*compiledContract, error) {
	c, validator, release, err := compile(cfg.Contract, capture)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	compiled := &compiledContract{
		Config:    cfg,
		Contract:  c,
		validator: validator,
		generator: generator.New(cfg.Generation, validator, validator),
		release:   release,
	}
	compiled.OperationModes, compiled.Warnings, err = resolveOperationModes(c, cfg.Operations)
	if err != nil {
		compiled.Close()
		return nil, err
	}
	return compiled, nil
}

func resolveOperationModes(c *contract.Contract, overrides map[string]config.OperationOverride) (map[string]config.ValidationMode, []string, error) {
	modes := make(map[string]config.ValidationMode, len(overrides))
	aliases := make(map[string]string)
	var warnings []string
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		op, ok := c.ResolveOperation(key)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("unresolved Operation override %q", key))
			continue
		}
		anchor := op.Anchor()
		if previous, ok := aliases[anchor]; ok {
			return nil, nil, fmt.Errorf("Operation overrides %q and %q both resolve to %q", previous, key, anchor)
		}
		aliases[anchor] = key
		modes[anchor] = overrides[key].ValidationMode
	}
	return modes, warnings, nil
}

// Close releases the compiled Contract after its users have drained.
func (c *compiledContract) Close() {
	if c != nil && c.release != nil {
		c.releaseOnce.Do(c.release)
	}
}

// ValidateRequest matches and validates the request before Rule matching. An
// empty CLI mode indicates that the CLI supplied no explicit override.
func (c *compiledContract) ValidateRequest(request *http.Request, cliMode config.ValidationMode) validation.InboundResult {
	return validation.Inbound(c.Contract, c.validator, request, c.OperationModes, cliMode, c.Config.Validation)
}

// NegotiateResponse applies the same inbound mode as request validation.
func (c *compiledContract) NegotiateResponse(op *contract.Operation, selection contract.ResponseSelection, accept []string, cliMode config.ValidationMode, rule *validation.RuleRepresentation) validation.RepresentationResult {
	mode := validation.EffectiveMode(c.OperationModes[op.Anchor()], cliMode, c.Config.Validation.Mode)
	return validation.NegotiateResponse(op, selection, accept, mode, rule)
}

// CheckResponse applies outbound enforcement for a Rule or example response.
// An empty Rule or CLI mode leaves the corresponding override unspecified.
func (c *compiledContract) CheckResponse(op *contract.Operation, status int, headers http.Header, body []byte, cliMode, ruleMode config.ValidationMode) validation.OutboundResult {
	var operationMode config.ValidationMode
	if op != nil {
		operationMode = c.OperationModes[op.Anchor()]
	}
	mode := validation.EffectiveMode(ruleMode, operationMode, cliMode, c.Config.Validation.Mode)
	return validation.Outbound(c.validator, op, status, headers, body, mode)
}

// ValidateResponse is the shared wire response validation port for the loaded Contract.
func (c *compiledContract) ValidateResponse(op *contract.Operation, status int, headers http.Header, body []byte) ([]validation.Violation, error) {
	return c.validator.ValidateResponse(op, status, headers, body)
}
