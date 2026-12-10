package libopenapi

import (
	"strconv"
	"strings"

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

func referenceRootRole(node *yaml.Node, targets referenceTargets) fieldRole {
	if externalEntryMap(node, targets) {
		return namedEntries
	}
	return objectFields
}

func externalEntryMap(node *yaml.Node, targets referenceTargets) bool {
	if node.Kind != yaml.MappingNode || len(targets) == 0 {
		return false
	}
	namedTarget := false
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		switch key {
		case "openapi", "$schema", "$id", "$ref", "type":
			if value.Kind != yaml.MappingNode {
				return false
			}
		case "properties", "patternProperties", "definitions", "$defs", "components", "paths":
			if len(targets[key]) != 0 || targets[key] == nil {
				return false
			}
		case "oneOf", "anyOf", "allOf", "prefixItems":
			if value.Kind == yaml.SequenceNode {
				return false
			}
		}
		if targets[key] != nil && value.Kind == yaml.MappingNode {
			namedTarget = true
		}
	}
	return namedTarget
}

const pointerProbePrefix = "\x00pointer-target:"

func (s *sourceReader) referenceProbeNode(node *yaml.Node, role fieldRole, targets referenceTargets) *yaml.Node {
	probe := node
	setProbeChild := func(i int, child *yaml.Node) {
		if probe == node {
			probe = cloneNode(node)
		}
		probe.Content[i] = child
	}
	if node.Kind == yaml.SequenceNode {
		for i, child := range node.Content {
			if cleaned := s.referenceProbeNode(child, role, targets[strconv.Itoa(i)]); cleaned != child {
				setProbeChild(i, cleaned)
			}
		}
		return probe
	}
	if node.Kind != yaml.MappingNode {
		return node
	}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		nextTargets := targets[key.Value]
		nextRole := referenceChildRole(role, key.Value, value.Kind, nextTargets)
		if role != literalFields && nextTargets != nil {
			if key.Value == "example" || key.Value == "examples" {
				// The vendor probe skips example data by key. Probe pointed-to entries in their structural role.
				probeKey := *key
				probeKey.Value = pointerProbePrefix + key.Value
				setProbeChild(i, &probeKey)
			}
		}
		if role == literalFields && (key.Value == "$ref" || key.Value == "$id") {
			// The vendor index also scans arbitrary instance data for references.
			s.literals = append(s.literals, literalKey{key, key.Value})
			key.Value = "\x00" + key.Value
		}
		if cleaned := s.referenceProbeNode(value, nextRole, nextTargets); cleaned != value {
			setProbeChild(i+1, cleaned)
		}
	}
	return probe
}

func referenceChildRole(role fieldRole, key string, kind yaml.Kind, target referenceTargets) fieldRole {
	next := childRole(role, key, kind)
	if role != literalFields && next == literalFields && target != nil {
		// Standalone files can use schema keywords as names for reference targets.
		return objectFields
	}
	return next
}

func childRole(role fieldRole, key string, kind yaml.Kind) fieldRole {
	switch role {
	case literalFields:
		return literalFields
	case namedEntries:
		return objectFields
	case componentSections:
		if strings.HasPrefix(key, "x-") {
			return literalFields
		}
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
	if strings.HasPrefix(key, "x-") {
		return literalFields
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
