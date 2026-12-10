package libopenapi

import (
	"strconv"

	"github.com/pb33f/go-yaml"
)

type fieldRole int

const (
	objectFields fieldRole = iota
	namedEntries
	componentSections
	namedExamples
	exampleFields
	literalFields
)

type literalKey struct {
	node *yaml.Node
	name string
}

func (s *sourceReader) maskLiteralKeys(node *yaml.Node, role fieldRole, targets referenceTargets) {
	if node.Kind == yaml.SequenceNode {
		for i, child := range node.Content {
			s.maskLiteralKeys(child, role, targets[strconv.Itoa(i)])
		}
		return
	}
	if node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		nextRole := childRole(role, key.Value, value.Kind)
		nextTargets := targets[key.Value]
		if role != literalFields && nextRole == literalFields && nextTargets != nil {
			// Standalone files can use schema keywords as names for reference targets.
			nextRole = objectFields
		}
		if role == literalFields && (key.Value == "$ref" || key.Value == "$id") {
			// The vendor index also scans arbitrary instance data for references.
			s.literals = append(s.literals, literalKey{key, key.Value})
			key.Value = "\x00" + key.Value
		}
		s.maskLiteralKeys(value, nextRole, nextTargets)
	}
}

func childRole(role fieldRole, key string, kind yaml.Kind) fieldRole {
	switch role {
	case literalFields:
		return literalFields
	case namedEntries:
		return objectFields
	case componentSections:
		if key == "examples" {
			return namedExamples
		}
		return namedEntries
	case namedExamples:
		return exampleFields
	case exampleFields:
		if key == "value" || key == "dataValue" {
			return literalFields
		}
	}
	switch key {
	case "default", "const", "enum", "example":
		return literalFields
	case "components":
		return componentSections
	case "examples":
		if kind == yaml.SequenceNode {
			return literalFields
		}
		return namedExamples
	case "properties", "patternProperties", "definitions", "$defs", "dependentSchemas", "dependencies",
		"paths", "webhooks", "responses", "headers", "links", "callbacks", "encoding", "content", "variables":
		return namedEntries
	default:
		return objectFields
	}
}

func (s *sourceReader) restoreLiteralKeys() {
	for _, key := range s.literals {
		key.node.Value = key.name
	}
}
