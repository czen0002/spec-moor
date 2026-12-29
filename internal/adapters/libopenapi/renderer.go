package libopenapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand"
	"mime"
	"slices"

	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/pb33f/libopenapi/renderer"
)

var errGeneration = errors.New("the response candidate could not be rendered")

func (v *requestValidator) Render(target generator.Target, seed int64) ([]byte, error) {
	mediaType, _, _ := mime.ParseMediaType(target.MediaType)
	if !isJSONMediaType(mediaType) && mediaType != "text/plain" {
		return nil, generator.ErrUnsupportedMedia
	}
	media, schema := v.generationMedia(target)
	if media == nil {
		return nil, errGeneration
	}
	if schema.declared && (schema.model == nil || schema.compiled == nil) {
		return nil, generator.ErrUncompiledResponseSchema
	}
	if !schema.declared && mediaType == "text/plain" {
		return []byte{}, nil
	}
	r := &renderer.SchemaRenderer{}
	r.SetSeed(seed)
	choices := rand.New(rand.NewSource(seed))
	plain := mediaType == "text/plain"
	root := renderRoot{schema.model, plain}
	prepared := v.renderSchemas[root]
	view := prepared.schema
	if prepared.samplesLiterals {
		view = v.buildRenderView(root, choices).schema
	}
	if view != nil && (plain || hasScalarComposition(view) &&
		slices.ContainsFunc(v.generationConjunction(nil, []*base.Schema{schema.model}), declaresScalarType)) {
		if branches := scalarRenderBranches(view, plain, make(map[*base.Schema]bool)); len(branches) != 0 {
			view = branches[uint64(seed)%uint64(len(branches))]
		}
	}
	value, _, err := renderCandidate(r, view)
	if err != nil {
		return nil, err
	}
	synthesesRemaining, bytesRemaining := renderer.DefaultMaxMockNodes, renderer.DefaultMaxMockBytes
	synthesize := func(parts []*base.Schema) (any, error) {
		if synthesesRemaining == 0 {
			return nil, errGeneration
		}
		synthesesRemaining--
		var schema *base.Schema
		switch len(parts) {
		case 0:
			return nil, nil
		case 1:
			schema = parts[0]
		default:
			schema = &base.Schema{}
			for _, part := range parts {
				schema.AllOf = append(schema.AllOf, base.CreateSchemaProxy(part))
			}
		}
		view := v.buildRenderView(renderRoot{schema, false}, choices).schema
		if view != nil && hasScalarComposition(view) {
			if branches := scalarRenderBranches(view, false, make(map[*base.Schema]bool)); len(branches) > 0 {
				view = branches[choices.Intn(len(branches))]
				if slices.Contains(view.Type, "string") && !hasGenerationLiteral(view) {
					view = stringConjunctionView(view, v.generationConjunction(nil, parts))
				}
			}
		}
		item, size, err := renderCandidate(r, view)
		bytesRemaining -= size
		if bytesRemaining < 0 {
			return nil, errGeneration
		}
		return item, err
	}
	value, err = v.repairResponse(value, v.generationConjunction(value, []*base.Schema{schema.model}), "", enrichmentFaker(seed), synthesize, 0)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil, errGeneration
	}
	if plain {
		return plainResponse(body)
	}
	return body, nil
}

func renderCandidate(r *renderer.SchemaRenderer, view *base.Schema) (any, int, error) {
	value, err := r.RenderSchemaWithError(view)
	if err != nil {
		return nil, 0, errGeneration
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil, 0, errGeneration
	}
	// Use the same scalar representation as response validation, including
	// exact numbers and the renderer's wrapped YAML constants.
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, 0, errGeneration
	}
	return value, len(body), nil
}

// Collect scalar rendering choices in declaration order. Different attempt
// seeds can select different alternatives; repair and validation still use the
// original schema.
func scalarRenderBranches(schema *base.Schema, filteredLiterals bool, seen map[*base.Schema]bool) []*base.Schema {
	if schema == nil || seen[schema] {
		return nil
	}
	seen[schema] = true
	if schema.Const != nil {
		if plainScalarLiteral(schema.Const) || schema.Const.ShortTag() == "!!null" {
			return []*base.Schema{schema}
		}
		return nil
	}
	if filteredLiterals && len(schema.Enum) != 0 {
		choices := make([]*base.Schema, 0, len(schema.Enum))
		for _, literal := range schema.Enum {
			choices = append(choices, &base.Schema{Const: literal})
		}
		return choices
	}
	scalar := slices.ContainsFunc(schema.Type, plainScalarType) || slices.Contains(schema.Type, "null")
	if len(schema.Type) != 0 && !scalar {
		return nil
	}
	if scalar && len(schema.Enum) != 0 {
		return []*base.Schema{schema}
	}
	var choices, genericConjuncts []*base.Schema
	for _, member := range schema.AllOf {
		if member == nil {
			continue
		}
		branches := scalarRenderBranches(member.Schema(), filteredLiterals, seen)
		if slices.ContainsFunc(branches, func(branch *base.Schema) bool {
			return branch.Const != nil || len(branch.Enum) != 0
		}) {
			choices = append(choices, branches...)
		} else {
			genericConjuncts = append(genericConjuncts, branches...)
		}
	}
	for _, members := range [][]*base.SchemaProxy{schema.OneOf, schema.AnyOf} {
		for _, member := range members {
			if member != nil {
				choices = append(choices, scalarRenderBranches(member.Schema(), filteredLiterals, seen)...)
			}
		}
	}
	if len(choices) != 0 {
		return choices
	}
	if len(genericConjuncts) != 0 {
		return genericConjuncts
	}
	if scalar {
		return []*base.Schema{schema}
	}
	return nil
}

func hasScalarComposition(schema *base.Schema) bool {
	return len(schema.AllOf) != 0 || len(schema.OneOf) != 0 || len(schema.AnyOf) != 0
}

func declaresScalarType(schema *base.Schema) bool {
	return slices.ContainsFunc(schema.Type, plainScalarType) &&
		!slices.Contains(schema.Type, "object") && !slices.Contains(schema.Type, "array")
}

func plainScalarType(kind string) bool {
	return scalarTypeKinds([]string{kind})&allPlainScalarKinds != 0
}

func plainScalarLiteral(node *yaml.Node) bool {
	return scalarLiteralKind(node)&allPlainScalarKinds != 0
}

type scalarKinds uint8

const (
	scalarString scalarKinds = 1 << iota
	scalarBoolean
	scalarInteger
	scalarFractional
	scalarNull
	allPlainScalarKinds = scalarString | scalarBoolean | scalarInteger | scalarFractional
)

func scalarTypeKinds(types []string) scalarKinds {
	var kinds scalarKinds
	for _, kind := range types {
		switch kind {
		case "string":
			kinds |= scalarString
		case "boolean":
			kinds |= scalarBoolean
		case "integer":
			kinds |= scalarInteger
		case "number":
			kinds |= scalarInteger | scalarFractional
		case "null":
			kinds |= scalarNull
		}
	}
	return kinds
}

func scalarLiteralKind(node *yaml.Node) scalarKinds {
	if node == nil {
		return 0
	}
	switch node.ShortTag() {
	case "!!str":
		return scalarString
	case "!!bool":
		return scalarBoolean
	case "!!null":
		return scalarNull
	case "!!int", "!!float":
		if n := authoredNumber(node); n != nil {
			if n.IsInt() {
				return scalarInteger
			}
			return scalarFractional
		}
	}
	return 0
}

func plainResponse(body []byte) ([]byte, error) {
	switch body[0] {
	case '"':
		var text string
		if err := json.Unmarshal(body, &text); err != nil {
			return nil, errGeneration
		}
		return []byte(text), nil
	case '{', '[', 'n':
		return nil, generator.ErrUnsupportedMedia
	default:
		return body, nil
	}
}

func (v *requestValidator) Examples(target generator.Target) generator.Examples {
	media, _ := v.generationMedia(target)
	if media == nil {
		return generator.Examples{}
	}
	mediaType, _, _ := mime.ParseMediaType(target.MediaType)
	result := generator.Examples{
		Singular:        exampleBytes(media.Example, mediaType),
		SingularPresent: media.Example != nil,
		Named:           make(map[string][]byte, media.Examples.Len()),
	}
	for name, example := range media.Examples.FromOldest() {
		if example.Value != nil {
			result.Named[name] = exampleBytes(example.Value, mediaType)
		}
	}
	return result
}

func exampleBytes(node *yaml.Node, mediaType string) []byte {
	if node == nil {
		return nil
	}
	if !isJSONMediaType(mediaType) && mediaType != "text/plain" {
		var value any
		if node.Decode(&value) == nil {
			if text, ok := value.(string); ok {
				return []byte(text)
			}
		}
		return nil
	}
	// The renderer's const path preserves exact numbers in YAML instance data.
	r := &renderer.SchemaRenderer{}
	value, err := r.RenderSchemaWithError(&base.Schema{Const: node})
	if err != nil {
		return nil
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	if mediaType == "text/plain" {
		body, _ = plainResponse(body)
	}
	return body
}

func (v *requestValidator) generationMedia(target generator.Target) (*v3.MediaType, responseSchema) {
	responses, err := v.operationResponses(target.Operation)
	if err != nil {
		return nil, responseSchema{}
	}
	declaration := target.Operation.ResponseDeclaration(target.Status)
	media := validation.FindResponseMediaType(declaration.MediaTypes, target.MediaType)
	response := responses.declarations[declaration.Key]
	if response.model == nil || media == "" {
		return nil, responseSchema{}
	}
	return response.model.Content.GetOrZero(media), response.media[media]
}
