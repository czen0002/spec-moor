package application

import (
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
	compiled, err := compileCapabilities(cfg, compile, capture)
	if err != nil {
		return nil, err
	}
	engine, err := rules.LoadInputs(cfg.Directory, compiled.Contract, capture)
	if err != nil {
		compiled.Close()
		return nil, err
	}
	compiled.Warnings = append(compiled.Warnings, engine.Warnings()...)
	return &Service{compiledContract: compiled, ruleEngine: engine}, nil
}
