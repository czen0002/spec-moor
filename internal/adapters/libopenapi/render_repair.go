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
		initialParts := len(parts)
		if slices.ContainsFunc(parts, func(part *base.Schema) bool { return part.DependentSchemas != nil }) {
			var err error
			data, parts, err = v.completeDependentProperties(data, parts, synthesize)
			if err != nil {
				return nil, err
			}
		}
		for _, name := range slices.Sorted(maps.Keys(data)) {
			value := data[name]
			properties := generationProperties(parts, name)
			children := v.generationConjunction(value, properties)
			if slices.ContainsFunc(children, isWriteOnly) {
				delete(data, name)
				continue
			}
			if v.violatesGenerationSchema(value, generationProperties(parts[initialParts:], name)) {
				var err error
				value, err = synthesize(properties)
				if err != nil {
					return nil, err
				}
				children = v.generationConjunction(value, properties)
			}
			child, err := v.repairResponse(value, children, name, faker, synthesize, depth+1)
			if err != nil {
				return nil, err
			}
			data[name] = child
		}
		return data, nil
	case []any:
		positional := !literal && slices.ContainsFunc(parts, hasPrefixItems)
		length := int64(len(data))
		if positional {
			minimum := minimumArrayItems(parts)
			// An alternative or conditional may require an otherwise optional item.
			if minimum == 0 && !slices.ContainsFunc(parts, func(part *base.Schema) bool {
				return len(part.OneOf) != 0 || len(part.AnyOf) != 0 || part.If != nil || part.Not != nil
			}) {
				return data[:0], nil
			}
			// The renderer can flatten nested homogeneous items into surplus positions.
			for _, part := range parts {
				if part.MaxItems != nil {
					length = min(length, *part.MaxItems)
				}
			}
			length = max(length, minimum)
		}
		for i := 0; int64(i) < length; i++ {
			schemas := generationItems(parts, i)
			repair := func(item any) (any, error) {
				return v.repairResponse(item, v.generationConjunction(item, schemas), "", faker, synthesize, depth+1)
			}
			present := i < len(data)
			var child any
			var err error
			if present {
				child, err = repair(data[i])
			}
			if !present || positional && (err != nil || v.violatesGenerationSchema(child, schemas)) {
				var item any
				item, err = synthesize(schemas)
				if err != nil {
					return nil, err
				}
				child, err = repair(item)
			}
			if err != nil {
				return nil, err
			}
			if present {
				data[i] = child
			} else {
				data = append(data, child)
			}
		}
		return data[:length], nil
	}
	return value, nil
}

func (v *requestValidator) violatesGenerationSchema(value any, schemas []*base.Schema) bool {
	return slices.ContainsFunc(schemas, func(schema *base.Schema) bool {
		match := v.responseSchemas.matchers[schema]
		return match != nil && !match(value)
	})
}

// Settle which triggers are visible before generating their required properties.
func (v *requestValidator) completeDependentProperties(rendered map[string]any, initial []*base.Schema, synthesize func([]*base.Schema) (any, error)) (map[string]any, []*base.Schema, error) {
	data := rendered
	values := maps.Clone(rendered)
	for range renderer.DefaultMaxMockDepth {
		parts := v.dependentConjunction(data, initial)
		required := requiredProperties(nil, parts)
		visible := make(map[string]any, len(data))
		changed := false
		for name, value := range values {
			_, originallyRendered := rendered[name]
			_, present := data[name]
			_, needed := slices.BinarySearch(required, name)
			allowed := (originallyRendered || needed) &&
				!slices.ContainsFunc(v.generationConjunction(value, generationProperties(parts, name)), isWriteOnly)
			if allowed {
				visible[name] = value
			}
			changed = changed || present != allowed
		}
		if changed {
			data = visible
			continue
		}
		if len(parts) == len(initial) {
			return visible, parts, nil
		}

		for _, name := range required {
			if _, known := values[name]; known {
				continue
			}
			children := generationProperties(parts, name)
			if slices.ContainsFunc(v.generationConjunction(nil, children), isWriteOnly) {
				continue
			}
			value, err := synthesize(children)
			if err != nil {
				return nil, nil, err
			}
			visible[name], values[name] = value, value
		}
		if len(data) == len(visible) {
			return visible, parts, nil
		}
		data = visible
	}
	return nil, nil, errGeneration
}

func (v *requestValidator) dependentConjunction(data map[string]any, initial []*base.Schema) []*base.Schema {
	parts := slices.Clone(initial)
	seen := make(map[*base.Schema]bool, len(parts))
	for _, part := range parts {
		seen[part] = true
	}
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
	return parts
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

func minimumArrayItems(parts []*base.Schema) int64 {
	var minimum int64
	for _, part := range parts {
		if part.MinItems != nil {
			minimum = max(minimum, *part.MinItems)
		}
		if part.Contains != nil {
			count := int64(1)
			if part.MinContains != nil {
				count = *part.MinContains
			}
			minimum = max(minimum, count)
		}
	}
	return minimum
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
