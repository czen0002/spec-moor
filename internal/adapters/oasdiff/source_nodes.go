package oasdiff

import (
	"fmt"
	"path/filepath"
	"reflect"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/diff"
	"go.yaml.in/yaml/v3"
)

type sourceNodes struct {
	bundle contract.SourceBundle
	files  map[string]map[contract.SourcePosition]*yaml.Node
}

func newSourceNodes(bundle contract.SourceBundle) sourceNodes {
	return sourceNodes{bundle: bundle, files: make(map[string]map[contract.SourcePosition]*yaml.Node)}
}

func (s sourceNodes) field(loc *specdiff.SourceLocation) *yaml.Node {
	if loc == nil {
		return nil
	}
	fields, ok := s.files[loc.SpecFile]
	if !ok {
		fields = make(map[contract.SourcePosition]*yaml.Node)
		s.files[loc.SpecFile] = fields
		if data, ok := s.bundle.ResolvedBytes(loc.SpecFile); ok {
			var doc yaml.Node
			if yaml.Unmarshal(data, &doc) == nil {
				indexFields(&doc, fields)
			}
		}
	}
	node := fields[contract.SourcePosition{Line: loc.SpecLine, Column: loc.SpecColumn}]
	if node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

func (s sourceNodes) member(field *specdiff.SourceLocation, name, memberKey string) *specdiff.SourceLocation {
	if node := s.field(field); node != nil {
		switch node.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(node.Content); i += 2 {
				key := node.Content[i]
				if key.Value == name {
					return &specdiff.SourceLocation{SpecFile: field.SpecFile, SpecLine: key.Line, SpecColumn: key.Column}
				}
			}
		case yaml.SequenceNode:
			for _, item := range node.Content {
				if item.Value == name {
					return &specdiff.SourceLocation{SpecFile: field.SpecFile, SpecLine: item.Line, SpecColumn: item.Column}
				}
				if item.Kind == yaml.MappingNode && memberKey != "" {
					for i := 0; i+1 < len(item.Content); i += 2 {
						key, value := item.Content[i], item.Content[i+1]
						if key.Value == memberKey && value.Value == name {
							return &specdiff.SourceLocation{SpecFile: field.SpecFile, SpecLine: key.Line, SpecColumn: key.Column}
						}
					}
				}
			}
		}
	}
	return field
}

func (s sourceNodes) sequenceItem(field *specdiff.SourceLocation, index int) *specdiff.SourceLocation {
	node := s.field(field)
	if node != nil && node.Kind == yaml.SequenceNode && index >= 0 && index < len(node.Content) {
		item := node.Content[index]
		return &specdiff.SourceLocation{SpecFile: field.SpecFile, SpecLine: item.Line, SpecColumn: item.Column}
	}
	return field
}

func indexFields(node *yaml.Node, fields map[contract.SourcePosition]*yaml.Node) {
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			fields[contract.SourcePosition{Line: key.Line, Column: key.Column}] = node.Content[i+1]
		}
	}
	for _, child := range node.Content {
		indexFields(child, fields)
	}
}

// The parser has no mapping key to stamp on a bare scalar or empty schema.
func restoreWholeFileSchemaOrigins(doc *openapi3.T, bundle contract.SourceBundle) {
	_ = doc.WalkSchemas(func(_ string, ref *openapi3.SchemaRef) error {
		schema := ref.Value
		if schema.Origin != nil && schema.Origin.Key != nil {
			return nil
		}
		target := ref.RefPath()
		if target == nil || target.Fragment != "" {
			return nil
		}
		data, ok := bundle.ResolvedBytes(filepath.Clean(filepath.FromSlash(target.Path)))
		if !ok {
			return nil
		}
		var doc yaml.Node
		if yaml.Unmarshal(data, &doc) == nil && len(doc.Content) == 1 {
			root := doc.Content[0]
			if schema.Origin == nil {
				schema.Origin = &openapi3.Origin{}
			}
			schema.Origin.Key = &openapi3.Location{File: target.EscapedPath(), Line: root.Line, Column: root.Column}
		}
		return nil
	})
}

func enrichSchemaOrigins(delta *diff.Diff, base, revision sourceNodes) {
	seen := make(map[*openapi3.Origin]bool)
	visit := func(node any) {
		schema, ok := node.(*diff.SchemaDiff)
		if !ok {
			return
		}
		if schema.EnumDiff != nil {
			base.locateEnum(schema.Base, seen)
			revision.locateEnum(schema.Revision, seen)
		}
		if schema.AlwaysDiff != nil {
			base.locateBooleanSchema(schema.Base)
			revision.locateBooleanSchema(schema.Revision)
		}
	}
	walkDiff(reflect.ValueOf(delta), visit)
	if delta.ParametersContext != nil {
		for _, operation := range delta.ParametersContext.Operations {
			walkDiff(reflect.ValueOf(operation.ParametersDiff), visit)
		}
	}
}

func (s sourceNodes) locateBooleanSchema(schema *openapi3.Schema) {
	if schema == nil || schema.Origin == nil || schema.Origin.Key == nil {
		return
	}
	origin := schema.Origin
	if _, ok := origin.Fields.Lookup("type"); ok {
		return
	}
	// The checker requests "type" on both sides of a boolean schema change.
	value := *origin.Key
	if schema.Always != nil {
		if node := s.field(originLocation(origin)); node != nil && node.ShortTag() == "!!bool" {
			value.Line, value.Column = node.Line, node.Column
		}
	}
	value.Name = "type"
	origin.Fields = append(origin.Fields, value)
}

// Give the checker locations for all enum values, including non-scalars and null.
func (s sourceNodes) locateEnum(schema *openapi3.Schema, seen map[*openapi3.Origin]bool) {
	if schema == nil || schema.Origin == nil || len(schema.Enum) == 0 || seen[schema.Origin] {
		return
	}
	origin := schema.Origin
	seen[origin] = true
	field, ok := origin.Fields.Lookup("enum")
	if !ok {
		return
	}
	items := make([]openapi3.Location, len(schema.Enum))
	node := s.field(sourceLocation(field.File, field.Line, field.Column))
	for i, value := range schema.Enum {
		item := field
		item.Name = fmt.Sprint(value)
		if node != nil && node.Kind == yaml.SequenceNode && len(node.Content) == len(items) {
			item.Line, item.Column = node.Content[i].Line, node.Content[i].Column
		}
		items[i] = item
	}
	if origin.Sequences == nil {
		origin.Sequences = make(map[string][]openapi3.Location)
	}
	origin.Sequences["enum"] = items
}
