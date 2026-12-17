package libopenapi

import (
	"fmt"

	"github.com/czen/specmoor/internal/contract"
	"github.com/pb33f/go-yaml"
)

// Preserve the resolved ref at each occurrence because identical spellings can have different resource bases.
func (f *capturedFile) buildResolvedSource(values map[*yaml.Node]string) error {
	input := resolvedSourceNode(f.node, values)
	data, err := yaml.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode resolved Contract source %q: %w", f.path, err)
	}
	var output yaml.Node
	if err := yaml.Unmarshal(data, &output); err != nil {
		return fmt.Errorf("decode resolved Contract source %q: %w", f.path, err)
	}
	positions := make(map[contract.SourcePosition]contract.SourcePosition)
	if !sourcePositions(input, &output, positions) {
		return fmt.Errorf("resolved Contract source %q changed YAML structure", f.path)
	}
	f.resolved = contract.ResolvedSource{Data: data, Positions: positions}
	return nil
}

func resolvedSourceNode(node *yaml.Node, values map[*yaml.Node]string) *yaml.Node {
	clone := cloneNode(node)
	if value, ok := values[node]; ok {
		clone.Value = value
	}
	for i, child := range node.Content {
		clone.Content[i] = resolvedSourceNode(child, values)
	}
	return clone
}

func sourcePositions(input, output *yaml.Node, positions map[contract.SourcePosition]contract.SourcePosition) bool {
	if input.Kind != output.Kind || len(input.Content) != len(output.Content) {
		return false
	}
	from := contract.SourcePosition{Line: output.Line, Column: output.Column}
	to := contract.SourcePosition{Line: input.Line, Column: input.Column}
	if from != to {
		positions[from] = to
	}
	for i, child := range input.Content {
		if !sourcePositions(child, output.Content[i], positions) {
			return false
		}
	}
	return true
}
