package application

import (
	"cmp"
	"errors"
	"slices"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
)

// OperationSummary describes an Operation without compiling validation or Rule behavior.
type OperationSummary struct {
	Anchor, ID, Method, Path        string
	RuleCount                       *int
	Security                        [][]contract.SecurityScheme
	RequestMediaTypes, ResponseKeys []string
}

// Operations lists Contract Operations by path, then method.
func Operations(in Input) ([]OperationSummary, []string, error) {
	discovery, err := loadOperationDiscovery(in)
	if err != nil {
		return nil, nil, err
	}
	ops := slices.SortedFunc(discovery.contract.Operations(), func(a, b contract.Operation) int {
		return cmp.Or(cmp.Compare(a.Path(), b.Path()), cmp.Compare(a.Method(), b.Method()))
	})
	summaries := make([]OperationSummary, 0, len(ops))
	for _, op := range ops {
		summaries = append(summaries, discovery.summarize(op))
	}
	return summaries, discovery.warnings, nil
}

// Inspect summarizes one Operation selected by ID or method/path anchor.
func Inspect(in Input, anchor string) (OperationSummary, []string, error) {
	discovery, err := loadOperationDiscovery(in)
	if err != nil {
		return OperationSummary{}, nil, err
	}
	op, ok := discovery.contract.ResolveOperation(anchor)
	if !ok {
		return OperationSummary{}, nil, errors.New("unknown Operation anchor")
	}
	return discovery.summarize(op), discovery.warnings, nil
}

type operationDiscovery struct {
	contract   *contract.Contract
	ruleCounts map[contract.Operation]int
	warnings   []string
}

func loadOperationDiscovery(in Input) (operationDiscovery, error) {
	cfg, err := resolveInput(in)
	if err != nil {
		return operationDiscovery{}, err
	}
	c, err := (libopenapi.Loader{}).Load(cfg.Contract)
	if err != nil {
		return operationDiscovery{}, err
	}
	_, warnings, err := resolveOperationModes(c, cfg.Operations)
	if err != nil {
		return operationDiscovery{}, err
	}
	discovery := operationDiscovery{contract: c, warnings: warnings}
	if in.ContractPath != "" {
		return discovery, nil
	}
	definitions, err := config.LoadRules(cfg.Directory)
	if err != nil {
		discovery.warnings = append(discovery.warnings, "Warning: Rule counts unavailable because Rule definitions could not be loaded")
		return discovery, nil
	}
	discovery.ruleCounts = make(map[contract.Operation]int)
	for _, definition := range definitions {
		anchor := contract.OperationAnchor(definition.OperationID, definition.Method, definition.Path)
		if op, ok := c.ResolveOperation(anchor); ok {
			discovery.ruleCounts[op]++
		}
	}
	return discovery, nil
}

func (d operationDiscovery) summarize(op contract.Operation) OperationSummary {
	summary := OperationSummary{
		Anchor: op.Anchor(), ID: op.ID(), Method: op.Method(), Path: op.Path(),
		Security: op.Security(), RequestMediaTypes: op.RequestMediaTypes(), ResponseKeys: op.ResponseKeys(),
	}
	if d.ruleCounts != nil {
		count := d.ruleCounts[op]
		summary.RuleCount = &count
	}
	return summary
}
