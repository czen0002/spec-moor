package libopenapi

import (
	"encoding/json"
	"maps"
	"math"
	"math/rand"
	"mime"
	"slices"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/pb33f/libopenapi/orderedmap"
)

type renderSchemaKey struct {
	model    *base.Schema
	required string
	scalars  scalarKinds
	nested   bool
}

type renderRoot struct {
	model *base.Schema
	plain bool
}

type renderView struct {
	schema          *base.Schema
	samplesLiterals bool
}

// buildRenderSchemas creates an immutable view for synthesis. The renderer
// otherwise consults schema examples and includes optional properties when
// required is empty. Retaining the original schema for repair keeps its full
// conjunctions and the authored numeric constraints available. Apply
// dependentSchemas during repair because the renderer assumes object triggers.
func (v *requestValidator) buildRenderSchemas() map[renderRoot]renderView {
	roots := make(map[renderRoot]renderView)
	for _, operation := range v.responses {
		for _, response := range operation.declarations {
			for media, schema := range response.media {
				kind, _, _ := mime.ParseMediaType(media)
				root := renderRoot{schema.model, kind == "text/plain"}
				if _, exists := roots[root]; !exists {
					roots[root] = v.buildRenderView(root, nil)
				}
			}
		}
	}
	return roots
}

func (v *requestValidator) buildRenderView(root renderRoot, choices *rand.Rand) renderView {
	views := make(map[renderSchemaKey]*base.Schema)
	var samplesLiterals bool
	var visit func(*base.Schema, []string, scalarKinds, bool) *base.Schema
	proxy := func(original *base.SchemaProxy, required []string, scalars scalarKinds, nested bool) *base.SchemaProxy {
		if original == nil {
			return nil
		}
		schema := visit(original.Schema(), required, scalars, nested)
		if original.IsReference() {
			return base.CreateSchemaProxyRefWithSchema(original.GetReference(), schema)
		}
		return base.CreateSchemaProxy(schema)
	}
	members := func(original []*base.SchemaProxy, required []string, scalars scalarKinds) []*base.SchemaProxy {
		translated := slices.Clone(original)
		for i, member := range translated {
			translated[i] = proxy(member, required, scalars, false)
		}
		return translated
	}
	visit = func(original *base.Schema, inherited []string, scalars scalarKinds, nested bool) *base.Schema {
		if original == nil {
			return nil
		}
		model := semanticSchema(v.responseSchemas.semantic, original)
		parts := v.generationConjunction(nil, []*base.Schema{model})
		selectNested := nested && hasScalarComposition(model) && slices.ContainsFunc(parts, declaresScalarType)
		if selectNested {
			scalars = allPlainScalarKinds | scalarNull
		}
		if scalars != 0 {
			for _, part := range parts {
				if len(part.Type) != 0 {
					scalars &= scalarTypeKinds(part.Type)
				}
			}
			if scalars == 0 {
				return &base.Schema{}
			}
		}
		required := requiredProperties(inherited, parts)
		encoded, _ := json.Marshal(required)
		key := renderSchemaKey{model, string(encoded), scalars, selectNested}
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
		if scalars != 0 {
			view.Type = slices.DeleteFunc(slices.Clone(view.Type), func(kind string) bool {
				return scalarTypeKinds([]string{kind})&scalars == 0
			})
		}
		if scalars != 0 && (view.Const != nil || len(view.Enum) != 0) {
			if view.Const != nil && scalarLiteralKind(view.Const)&scalars == 0 {
				return &base.Schema{}
			}
			if view.Const == nil {
				view.Enum = slices.DeleteFunc(slices.Clone(view.Enum), func(node *yaml.Node) bool {
					return scalarLiteralKind(node)&scalars == 0
				})
				if len(view.Enum) == 0 {
					return &base.Schema{}
				}
			}
		} else if view.Const == nil && len(view.Enum) != 0 &&
			(slices.Contains(view.Type, "boolean") || len(view.Type) == 0 && !slices.ContainsFunc(view.Enum, func(node *yaml.Node) bool {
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
					view.Properties.Set(name, proxy(property, nil, 0, true))
					view.Required = append(view.Required, name)
				}
			}
		}
		view.AllOf = members(model.AllOf, required, scalars)
		view.OneOf, view.AnyOf = members(model.OneOf, nil, scalars), members(model.AnyOf, nil, scalars)
		if model.Items != nil && model.Items.IsA() {
			items := *model.Items
			items.A = proxy(items.A, nil, 0, true)
			view.Items = &items
		}
		// The renderer samples using int64 arithmetic. Let repair handle numeric
		// regions that cannot be sampled without overflow.
		if unsafeRenderRange(model.Minimum, model.Maximum) {
			view.Minimum, view.Maximum = nil, nil
		}
		if selectNested {
			projectNestedScalar(&view)
		}
		if slices.ContainsFunc(parts, hasPrefixItems) && !slices.ContainsFunc(parts, hasGenerationLiteral) {
			switch {
			case rendersHomogeneousArray(&view):
				if minimum := minimumArrayItems(parts); minimum > 0 {
					view.MinItems = &minimum
				}
			case !slices.ContainsFunc(parts, rendersHomogeneousArray) &&
				!slices.ContainsFunc(parts, func(part *base.Schema) bool {
					return len(part.OneOf) != 0 || len(part.AnyOf) != 0
				}) &&
				slices.ContainsFunc(parts, declaresArrayType):
				// Seed an array for positional repair when rendering cannot supply one.
				view.Const = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			}
		}
		if view.Const == nil && len(view.Enum) != 0 && slices.ContainsFunc(view.Enum, containsNumericLiteral) {
			// The renderer decodes enum values through float64. Its const path
			// preserves authored numeric text, including inside containers.
			switch {
			case len(view.Enum) == 1:
				view.Const = view.Enum[0]
			case choices != nil:
				view.Const = view.Enum[choices.Intn(len(view.Enum))]
			default:
				samplesLiterals = true
			}
		}
		prepareStringBounds(&view)
		return &view
	}
	var scalars scalarKinds
	if root.plain {
		scalars = allPlainScalarKinds
	}
	schema := visit(root.model, nil, scalars, false)
	return renderView{schema, samplesLiterals}
}

func stringConjunctionView(selected *base.Schema, parts []*base.Schema) *base.Schema {
	view := *selected
	// shortcut: sample from one pattern, revisit if synthesis needs intersecting patterns.
	for _, part := range parts {
		if view.Pattern == "" {
			view.Pattern = part.Pattern
		}
		if part.MinLength != nil && (view.MinLength == nil || *part.MinLength > *view.MinLength) {
			view.MinLength = part.MinLength
		}
		if part.MaxLength != nil && (view.MaxLength == nil || *part.MaxLength < *view.MaxLength) {
			view.MaxLength = part.MaxLength
		}
	}
	if view.MinLength != nil && view.MaxLength != nil && *view.MinLength > *view.MaxLength {
		// The selected view can have a synthetic minimum for a short string.
		view.MinLength = view.MaxLength
	}
	prepareStringBounds(&view)
	return &view
}

func prepareStringBounds(view *base.Schema) {
	if !slices.Contains(view.Type, "string") || hasGenerationLiteral(view) || view.MaxLength == nil {
		return
	}
	if *view.MaxLength == 0 {
		// The renderer interprets a zero maximum as unbounded.
		view.Const = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}
	} else if view.MinLength == nil && *view.MaxLength > 0 && *view.MaxLength < 3 {
		view.MinLength = view.MaxLength
	}
}

func declaresArrayType(schema *base.Schema) bool {
	return slices.Contains(schema.Type, "array") && !slices.Contains(schema.Type, "object") &&
		!slices.ContainsFunc(schema.Type, plainScalarType)
}

func rendersHomogeneousArray(schema *base.Schema) bool {
	return declaresArrayType(schema) && schema.Items != nil && schema.Items.IsA() && !hasScalarComposition(schema) &&
		(schema.Properties == nil || schema.Properties.Len() == 0)
}

func containsNumericLiteral(node *yaml.Node) bool {
	seen := make(map[*yaml.Node]bool)
	var visit func(*yaml.Node) bool
	visit = func(node *yaml.Node) bool {
		if node == nil || seen[node] {
			return false
		}
		seen[node] = true
		switch node.ShortTag() {
		case "!!int", "!!float":
			return true
		}
		return visit(node.Alias) || slices.ContainsFunc(node.Content, visit)
	}
	return visit(node)
}

// The renderer handles scalar types before visiting alternatives. Surface the
// eligible alternatives directly for a nested scalar so it renders from them.
func projectNestedScalar(view *base.Schema) {
	choices := scalarRenderBranches(view, true, make(map[*base.Schema]bool))
	switch len(choices) {
	case 0:
		return
	case 1:
		*view = *choices[0]
		return
	}
	if slices.ContainsFunc(choices, func(choice *base.Schema) bool { return choice.Const == nil }) {
		// Preserve the original sampler for open-ended alternatives. Trying
		// a fixed first branch could prevent a valid oneOf result on every seed.
		return
	}
	literals := make([]*yaml.Node, 0, len(choices))
	for _, choice := range choices {
		literals = append(literals, choice.Const)
	}
	// The renderer's string path uses its per-attempt seed for enum values.
	*view = base.Schema{Type: []string{"string"}, Enum: literals}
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
