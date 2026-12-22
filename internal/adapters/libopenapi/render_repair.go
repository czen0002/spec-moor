package libopenapi

import (
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/pb33f/libopenapi/renderer"
)

func (v *requestValidator) repairResponse(value any, parts []*base.Schema, name string, faker *gofakeit.Faker, synthesize func([]*base.Schema) (any, error), depth int) (any, error) {
	if depth > renderer.DefaultMaxMockDepth {
		return nil, errGeneration
	}
	literal := slices.ContainsFunc(parts, hasGenerationLiteral)
	if literal {
		// Enrichment must not invalidate an authored object or array literal.
		faker = nil
	}
	switch data := value.(type) {
	case string:
		return v.enrichString(faker, name, data, parts), nil
	case json.Number:
		return repairNumber(data, parts)
	case map[string]any:
		if slices.ContainsFunc(parts, func(part *base.Schema) bool { return part.DependentSchemas != nil }) {
			for name, child := range data {
				if slices.ContainsFunc(v.generationConjunction(child, generationProperties(parts, name)), isWriteOnly) {
					delete(data, name)
				}
			}
			var err error
			parts, err = v.completeDependentProperties(data, parts, synthesize)
			if err != nil {
				return nil, err
			}
		}
		for _, name := range slices.Sorted(maps.Keys(data)) {
			children := v.generationConjunction(data[name], generationProperties(parts, name))
			if slices.ContainsFunc(children, isWriteOnly) {
				delete(data, name)
				continue
			}
			child, err := v.repairResponse(data[name], children, name, faker, synthesize, depth+1)
			if err != nil {
				return nil, err
			}
			data[name] = child
		}
	case []any:
		if !literal && slices.ContainsFunc(parts, hasPrefixItems) {
			var minimum int64
			for _, part := range parts {
				if part.MinItems != nil {
					minimum = max(minimum, *part.MinItems)
				}
			}
			for int64(len(data)) < minimum {
				item, err := synthesize(generationItems(parts, len(data)))
				if err != nil {
					return nil, err
				}
				data = append(data, item)
			}
		}
		for i, item := range data {
			children := v.generationConjunction(item, generationItems(parts, i))
			child, err := v.repairResponse(item, children, "", faker, synthesize, depth+1)
			if err != nil {
				return nil, err
			}
			data[i] = child
		}
		return data, nil
	}
	return value, nil
}

// An added property may itself trigger another schema on the same object.
func (v *requestValidator) completeDependentProperties(data map[string]any, parts []*base.Schema, synthesize func([]*base.Schema) (any, error)) ([]*base.Schema, error) {
	seen := make(map[*base.Schema]bool, len(parts))
	for _, part := range parts {
		seen[part] = true
	}
	for {
		count := len(parts)
		for i := 0; i < len(parts); i++ {
			for trigger, dependency := range parts[i].DependentSchemas.FromOldest() {
				if _, present := data[trigger]; !present {
					continue
				}
				for _, applicable := range v.generationConjunction(data, []*base.Schema{dependency.Schema()}) {
					if !seen[applicable] {
						parts = append(parts, applicable)
						seen[applicable] = true
					}
				}
			}
		}
		if len(parts) == count {
			return parts, nil
		}
		for _, name := range requiredProperties(nil, parts) {
			if _, present := data[name]; present {
				continue
			}
			children := generationProperties(parts, name)
			if slices.ContainsFunc(v.generationConjunction(nil, children), isWriteOnly) {
				continue
			}
			value, err := synthesize(children)
			if err != nil {
				return nil, err
			}
			data[name] = value
		}
	}
}

// The applicable constraints at one value are a conjunction. Follow alternatives
// only when an authored discriminator identifies which branch owns that value.
func (v *requestValidator) generationConjunction(value any, schemas []*base.Schema) []*base.Schema {
	var parts []*base.Schema
	seen := make(map[*base.Schema]bool)
	var visit func(*base.Schema)
	visit = func(schema *base.Schema) {
		schema = semanticSchema(v.responseSchemas.semantic, schema)
		if schema == nil || seen[schema] {
			return
		}
		seen[schema] = true
		parts = append(parts, schema)
		for _, member := range schema.AllOf {
			visit(member.Schema())
		}
		if object, ok := value.(map[string]any); ok && schema.Discriminator != nil {
			if tag, ok := object[schema.Discriminator.PropertyName].(string); ok {
				visit(v.discriminatedRepairBranch(schema, tag, schema.OneOf))
				visit(v.discriminatedRepairBranch(schema, tag, schema.AnyOf))
			}
		}
	}
	for _, schema := range schemas {
		visit(schema)
	}
	return parts
}

func (v *requestValidator) discriminatedRepairBranch(schema *base.Schema, tag string, branches []*base.SchemaProxy) *base.Schema {
	var mapped string
	if mapping := schema.Discriminator.Mapping; mapping != nil {
		var found bool
		mapped, found = mapping.Get(tag)
		if found && mapped == "" {
			return nil
		}
	}
	name := tag
	if mapped != "" {
		name = mapped
	}
	for _, member := range branches {
		ref := member.GetReference()
		if mapped != "" && ref == mapped {
			return member.Schema()
		}
		location, fragment, present := strings.Cut(ref, "#/components/schemas/")
		if !present {
			continue
		}
		// A bare mapping names a component in the document containing the discriminator.
		if mapped != "" && location != "" {
			file := v.locations.origins[v.locations.files[location]]
			if file == "" || file != v.locations.origins[schemaNode(schema)] {
				continue
			}
		}
		if componentName, err := url.PathUnescape(fragment); err == nil && pointerUnescapes.Replace(componentName) == name {
			return member.Schema()
		}
	}
	return nil
}

func generationProperties(parts []*base.Schema, name string) []*base.Schema {
	var children []*base.Schema
	for _, part := range parts {
		var property *base.SchemaProxy
		if part.Properties != nil {
			property = part.Properties.GetOrZero(name)
		}
		if property != nil {
			children = append(children, property.Schema())
		}
		matched := property != nil
		for pattern, proxy := range part.PatternProperties.FromOldest() {
			if expression, err := regexp.Compile(pattern); err == nil && expression.MatchString(name) {
				children = append(children, proxy.Schema())
				matched = true
			}
		}
		if !matched && part.AdditionalProperties != nil && part.AdditionalProperties.IsA() {
			children = append(children, part.AdditionalProperties.A.Schema())
		}
	}
	return children
}

func generationItems(parts []*base.Schema, index int) []*base.Schema {
	var children []*base.Schema
	for _, part := range parts {
		switch {
		case index < len(part.PrefixItems):
			children = append(children, part.PrefixItems[index].Schema())
		case part.Items != nil && part.Items.IsA():
			children = append(children, part.Items.A.Schema())
		}
	}
	return children
}

func hasPrefixItems(schema *base.Schema) bool {
	return len(schema.PrefixItems) != 0
}

func hasGenerationLiteral(schema *base.Schema) bool {
	return schema.Const != nil || len(schema.Enum) != 0
}

func isWriteOnly(schema *base.Schema) bool {
	return schema.WriteOnly != nil && *schema.WriteOnly
}
