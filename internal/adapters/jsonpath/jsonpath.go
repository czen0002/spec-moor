// Package jsonpath adapts the pinned JSONPath evaluator to decoded JSON values.
package jsonpath

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonpath/pkg/jsonpath"
)

type Expression struct {
	path *jsonpath.JSONPath
}

func Compile(expression string) (*Expression, error) {
	path, err := jsonpath.NewPath(expression)
	if err != nil {
		return nil, err
	}
	return &Expression{path: path}, nil
}

type Document struct {
	root *yaml.Node
}

// NewDocument adapts a value decoded by encoding/json with UseNumber.
// Building nodes from that value preserves JSON strings and number text.
func NewDocument(value any) *Document {
	return &Document{root: jsonNode(value)}
}

// Lookup returns the scalar result text and whether any node was selected.
func (e *Expression) Lookup(document *Document) ([]string, bool) {
	results := e.path.Query(document.root)
	var scalars []string
	for _, result := range results {
		if result.Kind == yaml.ScalarNode {
			scalars = append(scalars, result.Value)
		}
	}
	return scalars, len(results) > 0
}

func jsonNode(value any) *yaml.Node {
	node := &yaml.Node{Kind: yaml.ScalarNode}
	switch value := value.(type) {
	case nil:
		node.Tag, node.Value = "!!null", "null"
	case string:
		node.Tag, node.Value = "!!str", value
	case bool:
		node.Tag, node.Value = "!!bool", strconv.FormatBool(value)
	case json.Number:
		node.Tag, node.Value = "!!int", value.String()
		if strings.ContainsAny(node.Value, ".eE") {
			node.Tag = "!!float"
		}
	case []any:
		node.Kind, node.Tag = yaml.SequenceNode, "!!seq"
		node.Content = make([]*yaml.Node, 0, len(value))
		for _, element := range value {
			node.Content = append(node.Content, jsonNode(element))
		}
	case map[string]any:
		node.Kind, node.Tag = yaml.MappingNode, "!!map"
		node.Content = make([]*yaml.Node, 0, 2*len(value))
		for _, key := range slices.Sorted(maps.Keys(value)) {
			node.Content = append(node.Content, jsonNode(key), jsonNode(value[key]))
		}
	}
	return node
}
