package libopenapi

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type compiledPathParameter struct {
	schema        *base.Schema
	decodeContent func(string) (any, bool)
	valid         func(any) bool
}

// The pin validates parts of a path parameter in isolation. Compile the whole
// schema before serving so constraints also apply to the decoded collection.
func compilePathParameters(paths *v3.Paths, version float32) map[*v3.Parameter]compiledPathParameter {
	result := make(map[*v3.Parameter]compiledPathParameter)
	if paths == nil {
		return result
	}
	opts := options.NewValidationOptions(options.WithFormatAssertions())
	defer opts.Release()
	decoders := content.NewRegistry(content.StandardDecoderRegistrations(), nil)
	compile := func(parameters []*v3.Parameter) {
		for _, p := range parameters {
			if p.In != helpers.Path {
				continue
			}
			if _, exists := result[p]; exists {
				continue
			}
			entry := compiledPathParameter{schema: p.Schema.Schema()}
			if p.Schema == nil {
				media := p.Content.First()
				if media == nil || media.Value() == nil {
					continue
				}
				entry.schema = media.Value().Schema.Schema()
				entry.decodeContent = pathContentDecoder(decoders, media.Key(), media.Value())
				if media.Value().Schema == nil {
					entry.valid = func(any) bool { return true }
				}
			}
			compiled, err := schema_validation.CompileSchemaForValidation(
				entry.schema, schema_validation.SchemaValidationPurposeGeneric, opts, version)
			if err == nil && compiled != nil && compiled.CompiledSchema != nil {
				comp := compiled.CompiledSchema
				entry.valid = func(value any) bool { return comp.Validate(value) == nil }
			}
			result[p] = entry
		}
	}
	for _, path := range paths.PathItems.FromOldest() {
		compile(path.Parameters)
		for _, op := range path.GetOperations().FromOldest() {
			compile(op.Parameters)
		}
	}
	return result
}

func pathContentDecoder(registry *content.Registry, mediaType string, media *v3.MediaType) func(string) (any, bool) {
	decoder, mediaType, parameters := registry.Decoder(mediaType)
	schema := media.Schema.Schema()
	return func(raw string) (any, bool) {
		if decoder == nil {
			return nil, false
		}
		value, err := decoder.Decode(&content.DecodeInput{
			Body: strings.NewReader(unescapePathToken(raw)), MediaType: mediaType,
			Parameters: parameters, Schema: schema, Encoding: media.Encoding,
		})
		return value, err == nil
	}
}

func (v *requestValidator) validatePathParameters(match contract.RequestMatch, params []*v3.Parameter) []validation.Violation {
	var findings []validation.Violation
	for _, parameter := range params {
		entry, known := v.pathParameters[parameter]
		if !known {
			continue
		}
		raw, captured := match.EscapedPathParameter(parameter.Name)
		if !captured && (parameter.Required == nil || !*parameter.Required) {
			continue
		}
		if captured && entry.valid != nil && entry.accepts(parameter, raw) {
			continue
		}
		item := newViolation(validation.ParameterViolation, "The request parameter does not satisfy the Contract.")
		item.ParameterName, item.ParameterLocation = parameter.Name, helpers.Path
		v.locations.set(&item, parameter.GoLow().GetRootNode())
		if node := schemaNode(entry.schema); v.locations.origins[node] != item.SpecFile {
			v.locations.set(&item, node)
		}
		findings = append(findings, item)
	}
	return findings
}

func (p compiledPathParameter) accepts(parameter *v3.Parameter, raw string) bool {
	if p.decodeContent != nil {
		value, decoded := p.decodeContent(raw)
		return decoded && p.valid(value)
	}
	for _, kind := range pathParameterKinds(p.schema) {
		if value, ok := decodePathParameter(parameter, p.schema, kind, raw); ok && p.valid(value) {
			return true
		}
	}
	return false
}

func pathParameterKinds(schema *base.Schema) []string {
	if schema != nil && len(schema.Type) > 0 {
		return schema.Type
	}
	// Branch types inform decoding. The compiled schema decides which branches match.
	kinds := collectPathTypes(schema, nil, make(map[*base.Schema]bool))
	if !slices.Contains(kinds, helpers.String) {
		kinds = append(kinds, helpers.String)
	}
	return kinds
}

func collectPathTypes(schema *base.Schema, kinds []string, visited map[*base.Schema]bool) []string {
	if schema == nil || visited[schema] {
		return kinds
	}
	visited[schema] = true
	if len(schema.Type) > 0 {
		for _, kind := range schema.Type {
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
		return kinds
	}
	for _, alternatives := range [][]*base.SchemaProxy{schema.AllOf, schema.AnyOf, schema.OneOf} {
		for _, alternative := range alternatives {
			kinds = collectPathTypes(alternative.Schema(), kinds, visited)
		}
	}
	return kinds
}

func decodePathParameter(parameter *v3.Parameter, schema *base.Schema, kind, raw string) (any, bool) {
	style, explode := parameter.EffectiveStyle(), parameter.IsExploded()
	delimiter := ","
	switch style {
	case helpers.LabelStyle:
		value, ok := strings.CutPrefix(raw, ".")
		if !ok {
			return nil, false
		}
		raw = value
		if explode {
			delimiter = "."
		}
	case helpers.MatrixStyle:
		value, ok := strings.CutPrefix(raw, ";")
		if !ok {
			return nil, false
		}
		raw = value
		switch {
		case explode && (kind == helpers.Array || kind == helpers.Object):
			delimiter = ";"
		default:
			if strings.Contains(raw, ";") {
				return nil, false
			}
			name, value, _ := strings.Cut(raw, "=")
			if unescapePathToken(name) != parameter.Name {
				return nil, false
			}
			raw = value
		}
	}

	switch kind {
	case helpers.Array:
		parts := strings.Split(raw, delimiter)
		values := make([]any, len(parts))
		for i, token := range parts {
			if explode && style == helpers.MatrixStyle {
				name, value, _ := strings.Cut(token, "=")
				if unescapePathToken(name) != parameter.Name {
					return nil, false
				}
				token = value
			}
			item := instanceChild(schema, "", i, make(map[*base.Schema]bool)).Schema()
			values[i] = pathScalar(token, pathParameterKinds(item)...)
		}
		return values, true
	case helpers.Object:
		return decodePathObject(schema, raw, delimiter, explode, style == helpers.MatrixStyle)
	default:
		return pathScalar(raw, kind), true
	}
}

func decodePathObject(schema *base.Schema, raw, delimiter string, explode, matrix bool) (any, bool) {
	parts := strings.Split(raw, delimiter)
	values := make(map[string]any)
	for i := 0; i < len(parts); i++ {
		key := parts[i]
		var value string
		if explode {
			var hasValue bool
			key, value, hasValue = strings.Cut(key, "=")
			if !hasValue && !matrix {
				return nil, false
			}
		} else {
			i++
			if i == len(parts) {
				return nil, false
			}
			value = parts[i]
		}
		key = unescapePathToken(key)
		if _, exists := values[key]; exists {
			return nil, false
		}
		property := instanceChild(schema, key, -1, make(map[*base.Schema]bool)).Schema()
		if property == nil && schema.AdditionalProperties != nil && schema.AdditionalProperties.IsA() {
			property = schema.AdditionalProperties.A.Schema()
		}
		values[key] = pathScalar(value, pathParameterKinds(property)...)
	}
	return values, true
}

// Split style delimiters first, then decode each value in its own wire position.
func unescapePathToken(raw string) string {
	value, _ := url.PathUnescape(raw) // the matcher has already checked the escape sequences
	return value
}

func pathScalar(raw string, kinds ...string) any {
	value := unescapePathToken(raw)
	for _, kind := range kinds {
		switch kind {
		case helpers.String:
			return value
		case helpers.Integer:
			if n, err := helpers.ParseInteger(value); err == nil {
				return n
			}
		case helpers.Number:
			if n, err := helpers.ParseNumber(value); err == nil {
				return n
			}
		case helpers.Boolean:
			if b, err := strconv.ParseBool(value); err == nil {
				return b
			}
		}
	}
	return value
}
