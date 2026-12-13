package libopenapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime"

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
	if !isResponseJSON(mediaType) && mediaType != "text/plain" {
		return nil, generator.ErrUnsupportedMedia
	}
	media, schema := v.generationMedia(target)
	if media == nil || schema.declared && (schema.model == nil || schema.compiled == nil) {
		return nil, errGeneration
	}
	if !schema.declared && mediaType == "text/plain" {
		return []byte{}, nil
	}
	r := &renderer.SchemaRenderer{}
	r.SetSeed(seed)
	view := v.renderSchemas[schema.model]
	if mediaType == "text/plain" && view != nil && (len(view.OneOf) != 0 || len(view.AnyOf) != 0) {
		if scalar := plainScalarBranch(view, make(map[*base.Schema]bool)); scalar != nil {
			view = scalar
		}
	}
	value, err := r.RenderSchemaWithError(view)
	if err != nil {
		return nil, errGeneration
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil, errGeneration
	}
	// Use the same scalar representation as response validation, including
	// exact numbers and the renderer's wrapped YAML constants.
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, errGeneration
	}
	value, err = v.repairResponse(value, v.generationConjunction(value, []*base.Schema{schema.model}), "", enrichmentFaker(seed))
	if err != nil {
		return nil, errGeneration
	}
	body, err = json.Marshal(value)
	if err != nil {
		return nil, errGeneration
	}
	if mediaType == "text/plain" {
		return plainResponse(body)
	}
	return body, nil
}

// Select a scalar schema for rendering. Repair still follows the applicable
// constraints in the original schema, and validation checks the whole response.
func plainScalarBranch(schema *base.Schema, seen map[*base.Schema]bool) *base.Schema {
	if schema == nil || seen[schema] {
		return nil
	}
	seen[schema] = true
	if schema.Const != nil {
		switch schema.Const.ShortTag() {
		case "!!str", "!!int", "!!float", "!!bool":
			return schema
		default:
			return nil
		}
	}
	if len(schema.Type) != 0 {
		for _, kind := range schema.Type {
			switch kind {
			case "string", "integer", "number", "boolean":
				return schema
			}
		}
		return nil
	}
	for _, members := range [][]*base.SchemaProxy{schema.OneOf, schema.AnyOf} {
		for _, member := range members {
			if member != nil {
				if branch := plainScalarBranch(member.Schema(), seen); branch != nil {
					return branch
				}
			}
		}
	}
	return nil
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
		Singular: exampleBytes(media.Example, mediaType),
		Named:    make(map[string][]byte, media.Examples.Len()),
	}
	for name, example := range media.Examples.FromOldest() {
		if body := exampleBytes(example.Value, mediaType); body != nil {
			result.Named[name] = body
		}
	}
	return result
}

func exampleBytes(node *yaml.Node, mediaType string) []byte {
	if node == nil {
		return nil
	}
	if !isResponseJSON(mediaType) && mediaType != "text/plain" {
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
