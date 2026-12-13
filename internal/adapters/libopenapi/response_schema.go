package libopenapi

import (
	"maps"
	"slices"

	"github.com/pb33f/jsonschema/v6"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	lowbase "github.com/pb33f/libopenapi/datamodel/low/base"
)

func compileResponseSchema(model *base.Schema, opts *options.ValidationOptions, version float32) *jsonschema.Schema {
	if model != nil && model.ParentProxy.IsTransformedRefWithSiblings() {
		proxy := model.ParentProxy
		raw := proxy.GetReferenceNode()
		// The sibling view inlines the reference when rendered. Give the
		// resource compiler the authored node to preserve diagnostic locations.
		low := &lowbase.Schema{ParentProxy: proxy.GoLow()}
		node := *raw
		node.Content = slices.Clone(raw.Content)
		if err := low.Build(proxy.GoLow().GetContext(), &node, proxy.GoLow().GetIndex()); err != nil {
			return nil
		}
		low.RootNode = raw
		model = base.NewSchema(low)
	}
	compiled, err := schema_validation.CompileSchemaForValidation(model, schema_validation.SchemaValidationPurposeResponseBody, opts, version)
	if err != nil || compiled == nil || compiled.CompiledSchema == nil {
		return nil
	}
	schema := compiled.CompiledSchema
	allowOmittedWriteOnly(schema)
	return schema
}

// The validator prunes required names declared beside writeOnly properties.
// A conjunction can declare each in different members, and an alternative
// can declare writeOnly for only its matching instances. Prepare replacements
// before updating the response's private compiled graph so shared references
// retain their own requirements.
func allowOmittedWriteOnly(root *jsonschema.Schema) {
	seen := make(map[*jsonschema.Schema]bool)
	replacements := make(map[*jsonschema.Schema]*jsonschema.Schema)
	var visit func(*jsonschema.Schema)
	visit = func(schema *jsonschema.Schema) {
		if schema == nil || seen[schema] {
			return
		}
		seen[schema] = true
		writeOnly := make(map[string]bool)
		alternatives := make(map[string][]*jsonschema.Schema)
		branchOmissions := func(branch, condition *jsonschema.Schema) {
			responseConjunction(branch, func(part *jsonschema.Schema) {
				responseWriteOnlyNames(part, func(name string) {
					alternatives[name] = append(alternatives[name], condition)
				})
			})
		}
		responseConjunction(schema, func(member *jsonschema.Schema) {
			responseWriteOnlyNames(member, func(name string) { writeOnly[name] = true })
			for _, group := range [][]*jsonschema.Schema{member.OneOf, member.AnyOf} {
				for _, branch := range group {
					branchOmissions(branch, branch)
				}
			}
			// The condition selects the branch even when its other constraints fail.
			if member.If != nil {
				branchOmissions(member.Then, member.If)
				branchOmissions(member.Else, &jsonschema.Schema{Location: member.Location, Not: member.If})
			}
			for _, trigger := range slices.Sorted(maps.Keys(member.DependentSchemas)) {
				condition := &jsonschema.Schema{Location: member.Location, Required: []string{trigger}}
				branchOmissions(member.DependentSchemas[trigger], condition)
			}
		})
		if len(writeOnly) != 0 || len(alternatives) != 0 {
			if replacement := responseWithOmissions(schema, writeOnly, alternatives, make(map[*jsonschema.Schema]*jsonschema.Schema)); replacement != schema {
				replacements[schema] = replacement
			}
		}
		for _, child := range []*jsonschema.Schema{
			schema.Ref, schema.Not, schema.If, schema.Then, schema.Else, schema.PropertyNames,
			schema.Contains, schema.Items2020, schema.UnevaluatedProperties, schema.UnevaluatedItems,
			schema.ContentSchema, schema.RecursiveRef,
		} {
			visit(child)
		}
		for _, group := range [][]*jsonschema.Schema{schema.AllOf, schema.AnyOf, schema.OneOf, schema.PrefixItems} {
			for _, child := range group {
				visit(child)
			}
		}
		for _, child := range schema.Properties {
			visit(child)
		}
		for _, child := range schema.PatternProperties {
			visit(child)
		}
		for _, child := range schema.DependentSchemas {
			visit(child)
		}
		for _, child := range schema.Dependencies {
			dependency, _ := child.(*jsonschema.Schema)
			visit(dependency)
		}
		items, _ := schema.Items.([]*jsonschema.Schema)
		for _, item := range items {
			visit(item)
		}
		for _, value := range []any{schema.Items, schema.AdditionalProperties, schema.AdditionalItems} {
			child, _ := value.(*jsonschema.Schema)
			visit(child)
		}
		if schema.DynamicRef != nil {
			visit(schema.DynamicRef.Ref)
		}
	}
	visit(root)
	for original, replacement := range replacements {
		*original = *replacement
	}
}

func responseWriteOnlyNames(schema *jsonschema.Schema, visit func(string)) {
	for name, property := range schema.Properties {
		responseConjunction(property, func(part *jsonschema.Schema) {
			if part.WriteOnly {
				visit(name)
			}
		})
	}
}

func responseConjunction(root *jsonschema.Schema, visit func(*jsonschema.Schema)) {
	seen := make(map[*jsonschema.Schema]bool)
	var walk func(*jsonschema.Schema)
	walk = func(schema *jsonschema.Schema) {
		if schema == nil || seen[schema] {
			return
		}
		seen[schema] = true
		visit(schema)
		walk(schema.Ref)
		for _, member := range schema.AllOf {
			walk(member)
		}
	}
	walk(root)
}

func responseWithOmissions(schema *jsonschema.Schema, names map[string]bool, alternatives map[string][]*jsonschema.Schema, seen map[*jsonschema.Schema]*jsonschema.Schema) *jsonschema.Schema {
	if schema == nil {
		return nil
	}
	if result, exists := seen[schema]; exists {
		return result
	}
	seen[schema] = schema
	result := *schema
	result.Ref = responseWithOmissions(schema.Ref, names, alternatives, seen)
	var members []*jsonschema.Schema
	for i, member := range schema.AllOf {
		replacement := responseWithOmissions(member, names, alternatives, seen)
		if replacement == member {
			continue
		}
		if members == nil {
			members = slices.Clone(schema.AllOf)
		}
		members[i] = replacement
	}
	for _, name := range schema.Required {
		if branches := alternatives[name]; !names[name] && len(branches) != 0 {
			if members == nil {
				members = slices.Clone(schema.AllOf)
			}
			members = append(members, responseRequiredUnless(schema.Location, name, branches))
		}
	}
	omit := func(name string) bool { return names[name] || len(alternatives[name]) != 0 }
	if slices.ContainsFunc(schema.Required, omit) {
		result.Required = slices.DeleteFunc(slices.Clone(schema.Required), omit)
	}
	if members != nil {
		result.AllOf = members
	}
	if result.Ref != schema.Ref || len(result.Required) != len(schema.Required) || members != nil {
		seen[schema] = &result
	}
	return seen[schema]
}

func responseRequiredUnless(location, name string, branches []*jsonschema.Schema) *jsonschema.Schema {
	// The negative condition tests branch membership without contributing any
	// evaluated properties. Keep the authored schema location for required.
	matches := &jsonschema.Schema{Location: location}
	for _, branch := range branches {
		matches.AnyOf = append(matches.AnyOf, &jsonschema.Schema{Location: location, Ref: branch})
	}
	return &jsonschema.Schema{
		Location: location,
		If:       &jsonschema.Schema{Location: location, Not: matches},
		Then:     &jsonschema.Schema{Location: location, Required: []string{name}},
	}
}
