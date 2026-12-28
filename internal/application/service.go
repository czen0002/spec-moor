package application

import (
	"errors"
	"slices"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/rules"
)

// Service is a compiled Contract with its Rule engine and pinned Fixtures.
type Service struct {
	*compiledContract
	ruleEngine *rules.Engine
}

func LoadService(startDir, configDir string) (*Service, error) {
	cfg, err := config.LoadService(startDir, configDir)
	if err != nil {
		return nil, err
	}
	return compileService(cfg, (libopenapi.Loader{}).CompileInputs, nil)
}

func compileService(cfg config.Service, compile compileContract, capture *inputs.Capture) (*Service, error) {
	return compileCandidate(cfg, compile, capture, "")
}

// A standalone Contract has no Service directory or Rule files.
func compileCandidate(cfg config.Service, compile compileContract, capture *inputs.Capture, enableID string) (*Service, error) {
	compiled, err := compileCapabilities(cfg, compile, capture)
	if err != nil {
		return nil, err
	}
	engine, err := compileCandidateRules(cfg.Directory, compiled, capture, enableID)
	if err != nil {
		compiled.Close()
		return nil, err
	}
	compiled.Warnings = append(compiled.Warnings, engine.Warnings()...)
	return &Service{compiledContract: compiled, ruleEngine: engine}, nil
}

func compileCandidateRules(directory string, compiled *compiledContract, capture *inputs.Capture, enableID string) (*rules.Engine, error) {
	var defs []config.Rule
	if directory != "" {
		var err error
		defs, err = config.LoadRuleInputs(directory, capture)
		if err != nil {
			return nil, err
		}
	}
	if enableID != "" {
		i := slices.IndexFunc(defs, func(rule config.Rule) bool { return rule.ID == enableID })
		if i < 0 {
			return nil, errors.New("unknown Rule ID")
		}
		if defs[i].Enabled {
			return nil, errors.New("Rule is already enabled")
		}
		// Definitions belong to this load. Only the compiled candidate sees the override.
		defs[i].Enabled = true
	}
	return rules.Compile(directory, compiled.Contract, defs, capture)
}
