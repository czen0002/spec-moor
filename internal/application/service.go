package application

import (
	"fmt"
	"maps"
	"slices"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
)

// Service is the loaded configuration, Contract and resolved Operation overrides.
type Service struct {
	Config         config.Service
	Contract       *contract.Contract
	OperationModes map[string]config.ValidationMode
	Warnings       []string
}

func LoadService(startDir, configDir string) (*Service, error) {
	cfg, err := config.LoadService(startDir, configDir)
	if err != nil {
		return nil, err
	}
	c, err := (libopenapi.Loader{}).Load(cfg.Contract)
	if err != nil {
		return nil, err
	}
	service := &Service{
		Config:         cfg,
		Contract:       c,
		OperationModes: make(map[string]config.ValidationMode),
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
			return nil, fmt.Errorf("Operation overrides %q and %q both resolve to %q", previous, key, anchor)
		}
		aliases[anchor] = key
		service.OperationModes[anchor] = cfg.Operations[key].ValidationMode
	}
	return service, nil
}
