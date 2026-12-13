package libopenapi

import (
	"encoding/json"
	"maps"
	"math"
	"slices"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/pb33f/libopenapi/orderedmap"
)

type renderSchemaKey struct {
	model    *base.Schema
	required string
}

// buildRenderSchemas creates an immutable view for synthesis. The renderer
// otherwise consults schema examples and includes optional properties when
// required is empty. Retaining the original schema for repair keeps its full
// conjunctions and the authored numeric constraints available. Leave
// dependentSchemas to validation because the renderer assumes object triggers.
func (v *requestValidator) buildRenderSchemas() map[*base.Schema]*base.Schema {
	roots := make(map[*base.Schema]*base.Schema)
	views := make(map[renderSchemaKey]*base.Schema)
	var visit func(*base.Schema, []string) *base.Schema
	proxy := func(original *base.SchemaProxy, required []string) *base.SchemaProxy {
		if original == nil {
			return nil
		}
		schema := visit(original.Schema(), required)
		if original.IsReference() {
			return base.CreateSchemaProxyRefWithSchema(original.GetReference(), schema)
		}
		return base.CreateSchemaProxy(schema)
	}
	members := func(original []*base.SchemaProxy, required []string) []*base.SchemaProxy {
		translated := slices.Clone(original)
		for i, member := range translated {
			translated[i] = proxy(member, required)
		}
		return translated
	}
	visit = func(original *base.Schema, inherited []string) *base.Schema {
		if original == nil {
			return nil
		}
		model := semanticSchema(v.responseSchemas.semantic, original)
		required := requiredProperties(inherited, v.generationConjunction(nil, []*base.Schema{model}))
		encoded, _ := json.Marshal(required)
		key := renderSchemaKey{model, string(encoded)}
		if view, exists := views[key]; exists {
			return view
		}
		// Supply only the authored hints used by the renderer. Copying the
		// parser identity would let its memoization reuse another required set.
		view := base.Schema{
			Type: model.Type, Format: model.Format, Pattern: model.Pattern, Enum: model.Enum, Const: model.Const,
			MinLength: model.MinLength, MaxLength: model.MaxLength, Minimum: model.Minimum, Maximum: model.Maximum,
			MinItems: model.MinItems, Items: model.Items,
		}
		if view.Const == nil && len(view.Enum) != 0 &&
			(slices.Equal(view.Type, []string{"boolean"}) || len(view.Type) == 0 && !slices.ContainsFunc(view.Enum, func(node *yaml.Node) bool {
				return !plainScalarLiteral(node)
			})) {
			if len(view.Enum) == 1 {
				// The vendor's const path preserves exact numeric literals.
				view.Const = view.Enum[0]
			} else {
				// The vendor's string path samples enum values using the seed
				// and returns their native YAML types.
				view.Type = []string{"string"}
			}
		}
		views[key] = &view
		if model.Properties != nil {
			view.Properties = orderedmap.New[string, *base.SchemaProxy]()
			for _, name := range required {
				if property := model.Properties.GetOrZero(name); property != nil {
					view.Properties.Set(name, proxy(property, nil))
					view.Required = append(view.Required, name)
				}
			}
		}
		view.AllOf = members(model.AllOf, required)
		view.OneOf, view.AnyOf = members(model.OneOf, nil), members(model.AnyOf, nil)
		if model.Items != nil && model.Items.IsA() {
			items := *model.Items
			items.A = proxy(items.A, nil)
			view.Items = &items
		}
		if model.MinLength == nil && model.MaxLength != nil && *model.MaxLength > 0 && *model.MaxLength < 3 {
			view.MinLength = model.MaxLength
		}
		// The renderer samples using int64 arithmetic. Let repair handle numeric
		// regions that cannot be sampled without overflow.
		if unsafeRenderRange(model.Minimum, model.Maximum) {
			view.Minimum, view.Maximum = nil, nil
		}
		return &view
	}
	for _, operation := range v.responses {
		for _, response := range operation.declarations {
			for _, schema := range response.media {
				roots[schema.model] = visit(schema.model, nil)
			}
		}
	}
	return roots
}

func requiredProperties(inherited []string, parts []*base.Schema) []string {
	names := make(map[string]struct{})
	for _, name := range inherited {
		names[name] = struct{}{}
	}
	for _, part := range parts {
		for _, name := range part.Required {
			names[name] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(names))
}

func unsafeRenderRange(lower, upper *float64) bool {
	minimum, maximum := float64(1), float64(100)
	if lower != nil {
		minimum = *lower
	}
	if upper != nil {
		maximum = *upper
	}
	return math.IsNaN(minimum) || math.IsNaN(maximum) || minimum < math.MinInt64 || minimum >= math.MaxInt64 ||
		maximum < math.MinInt64 || maximum >= math.MaxInt64 || maximum-minimum >= math.MaxInt64
}
