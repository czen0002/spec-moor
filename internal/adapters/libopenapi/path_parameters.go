package libopenapi

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/jsonschema/v6"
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
	kinds         []string
	shapes        [][]*jsonschema.Schema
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
				if entry.decodeContent == nil {
					entry.kinds = pathParameterKinds(comp)
					if slices.Contains(entry.kinds, helpers.Array) || slices.Contains(entry.kinds, helpers.Object) {
						entry.shapes = pathCollectionShapes(comp, make(map[*jsonschema.Schema]bool))
					}
				}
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
	for _, kind := range p.kinds {
		if kind != helpers.Array && kind != helpers.Object {
			if value, ok := decodePathParameter(parameter, nil, kind, raw); ok && p.valid(value) {
				return true
			}
			continue
		}
		for _, shape := range p.shapes {
			if value, ok := decodePathParameter(parameter, shape, kind, raw); ok && p.valid(value) {
				return true
			}
		}
	}
	return false
}

func pathParameterKinds(schemas ...*jsonschema.Schema) []string {
	var kinds []string
	visited := make(map[*jsonschema.Schema]bool)
	for _, schema := range schemas {
		kinds = collectPathTypes(schema, kinds, visited)
	}
	// Branch types inform decoding. The compiled schema decides which branches match.
	if !slices.Contains(kinds, helpers.String) {
		kinds = append(kinds, helpers.String)
	}
	return kinds
}

func collectPathTypes(schema *jsonschema.Schema, kinds []string, visited map[*jsonschema.Schema]bool) []string {
	if schema == nil || visited[schema] {
		return kinds
	}
	visited[schema] = true
	if schema.Types != nil {
		for _, kind := range schema.Types.ToStrings() {
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
		return kinds
	}
	kinds = collectPathTypes(schema.Ref, kinds, visited)
	for _, alternatives := range [][]*jsonschema.Schema{schema.AllOf, schema.AnyOf, schema.OneOf} {
		for _, alternative := range alternatives {
			kinds = collectPathTypes(alternative, kinds, visited)
		}
	}
	return kinds
}

// Collection alternatives guide coercion as a unit. Build the shapes once so
// request validation never enumerates combinations of individual wire tokens.
func pathCollectionShapes(schema *jsonschema.Schema, visiting map[*jsonschema.Schema]bool) [][]*jsonschema.Schema {
	if schema == nil || visiting[schema] {
		return nil
	}
	visiting[schema] = true
	defer delete(visiting, schema)

	shapes := [][]*jsonschema.Schema{{schema}}
	shapes = combinePathShapes(shapes, pathCollectionShapes(schema.Ref, visiting))
	for _, conjunct := range schema.AllOf {
		shapes = combinePathShapes(shapes, pathCollectionShapes(conjunct, visiting))
	}
	for _, alternatives := range [][]*jsonschema.Schema{schema.AnyOf, schema.OneOf} {
		var choices [][]*jsonschema.Schema
		for _, alternative := range alternatives {
			choices = append(choices, pathCollectionShapes(alternative, visiting)...)
		}
		shapes = combinePathShapes(shapes, choices)
	}
	return shapes
}

func combinePathShapes(shapes, choices [][]*jsonschema.Schema) [][]*jsonschema.Schema {
	if len(choices) == 0 {
		return shapes
	}
	var result [][]*jsonschema.Schema
	for _, shape := range shapes {
		for _, choice := range choices {
			result = append(result, slices.Concat(shape, choice))
		}
	}
	return result
}

func decodePathParameter(parameter *v3.Parameter, shape []*jsonschema.Schema, kind, raw string) (any, bool) {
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
			var items []*jsonschema.Schema
			for _, schema := range shape {
				if item := pathItemSchema(schema, i); item != nil {
					items = append(items, item)
				}
			}
			value, ok := decodePathScalar(token, items)
			if !ok {
				return nil, false
			}
			values[i] = value
		}
		return values, true
	case helpers.Object:
		return decodePathObject(shape, raw, delimiter, explode, style == helpers.MatrixStyle)
	default:
		return pathScalar(unescapePathToken(raw), kind)
	}
}

func pathItemSchema(schema *jsonschema.Schema, index int) *jsonschema.Schema {
	if index < len(schema.PrefixItems) {
		return schema.PrefixItems[index]
	}
	if schema.Items2020 != nil {
		return schema.Items2020
	}
	switch items := schema.Items.(type) {
	case *jsonschema.Schema:
		return items
	case []*jsonschema.Schema:
		if index < len(items) {
			return items[index]
		}
		additional, _ := schema.AdditionalItems.(*jsonschema.Schema)
		return additional
	}
	return nil
}

func decodePathObject(shape []*jsonschema.Schema, raw, delimiter string, explode, matrix bool) (any, bool) {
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
		var properties []*jsonschema.Schema
		for _, schema := range shape {
			properties = appendPathPropertySchemas(properties, schema, key)
		}
		decoded, ok := decodePathScalar(value, properties)
		if !ok {
			return nil, false
		}
		values[key] = decoded
	}
	return values, true
}

func appendPathPropertySchemas(schemas []*jsonschema.Schema, parent *jsonschema.Schema, name string) []*jsonschema.Schema {
	before := len(schemas)
	if property := parent.Properties[name]; property != nil {
		schemas = append(schemas, property)
	}
	for pattern, property := range parent.PatternProperties {
		if pattern.MatchString(name) {
			schemas = append(schemas, property)
		}
	}
	if len(schemas) == before {
		if additional, ok := parent.AdditionalProperties.(*jsonschema.Schema); ok {
			schemas = append(schemas, additional)
		}
	}
	return schemas
}

// Split style delimiters first, then decode each value in its own wire position.
func unescapePathToken(raw string) string {
	value, _ := url.PathUnescape(raw) // the matcher has already checked the escape sequences
	return value
}

func decodePathScalar(raw string, schemas []*jsonschema.Schema) (any, bool) {
	value := unescapePathToken(raw)
	for _, kind := range pathParameterKinds(schemas...) {
		candidate, ok := pathScalar(value, kind)
		if ok && !slices.ContainsFunc(schemas, func(schema *jsonschema.Schema) bool {
			return schema.Validate(candidate) != nil
		}) {
			return candidate, true
		}
	}
	return nil, false
}

func pathScalar(value, kind string) (any, bool) {
	switch kind {
	case helpers.String:
		return value, true
	case helpers.Integer:
		n, err := helpers.ParseInteger(value)
		return n, err == nil
	case helpers.Number:
		n, err := helpers.ParseNumber(value)
		return n, err == nil
	case helpers.Boolean:
		b, err := strconv.ParseBool(value)
		return b, err == nil
	default:
		return nil, false
	}
}
