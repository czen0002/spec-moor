package libopenapi

import (
	"fmt"
	"slices"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/go-yaml/plugin/loaderlimits"
	"github.com/pb33f/libopenapi/utils"
)

type aliasExpansion struct {
	active      map[*yaml.Node]bool
	limits      loaderlimits.Plugin
	visited     int
	aliasVisits int
}

func expandYAMLAliases(root *yaml.Node) error {
	expansion := aliasExpansion{active: make(map[*yaml.Node]bool)}
	node, err := expansion.expand(root, false)
	if err == nil {
		*root = *node
	}
	return err
}

func (e *aliasExpansion) expand(node *yaml.Node, copying bool) (*yaml.Node, error) {
	e.visited++
	if copying {
		e.aliasVisits++
		if err := e.limits.CheckAlias(e.aliasVisits, e.visited); err != nil {
			return nil, err
		}
	}
	if node.Kind == yaml.AliasNode {
		target := node.Alias
		if target == nil || e.active[target] {
			return nil, fmt.Errorf("invalid or recursive YAML alias at %d:%d", node.Line, node.Column)
		}
		e.active[target] = true
		clone, err := e.expand(target, true)
		delete(e.active, target)
		if err != nil {
			return nil, err
		}
		clone.Line, clone.Column = node.Line, node.Column
		return clone, nil
	}

	result := node
	if copying {
		result = cloneNode(node)
		result.Anchor = ""
	}
	for i, child := range node.Content {
		resolved, err := e.expand(child, copying)
		if err != nil {
			return nil, err
		}
		if resolved != child {
			if result == node {
				result = cloneNode(node)
			}
			result.Content[i] = resolved
		}
	}
	return utils.ResolveMergeNodes(result), nil
}

func cloneNode(node *yaml.Node) *yaml.Node {
	clone := *node
	clone.Content = slices.Clone(node.Content)
	return &clone
}
