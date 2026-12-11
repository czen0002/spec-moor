package libopenapi

import (
	"encoding/json"
	"iter"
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
	collection    *jsonschema.Schema
	literals      []any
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
						entry.collection = comp
						entry.literals = requiredPathLiterals(comp, make(map[*jsonschema.Schema]bool))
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
		if p.acceptsStyle(parameter, kind, raw) {
			return true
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

// Visit one combination of collection branches at a time, with Ref and AllOf
// contributing mandatory constraints. The yielded slice is borrowed.
func pathCollectionShapes(root *jsonschema.Schema, kind string, alternatives int) iter.Seq[[]*jsonschema.Schema] {
	type step struct {
		choices []*jsonschema.Schema
		next    *step
	}
	return func(yield func([]*jsonschema.Schema) bool) {
		remaining := alternatives
		var shape []*jsonschema.Schema
		visiting := make(map[*jsonschema.Schema]bool)
		var visit func(*step) bool
		visit = func(current *step) bool {
			if current == nil {
				return yield(shape)
			}
			for i, schema := range current.choices {
				if i != 0 {
					if remaining == 0 {
						return false
					}
					remaining--
				}
				if visiting[schema] {
					if !visit(current.next) {
						return false
					}
					continue
				}
				if schema.Types != nil && !slices.Contains(schema.Types.ToStrings(), kind) {
					continue
				}
				next := current.next
				for _, choices := range [][]*jsonschema.Schema{schema.OneOf, schema.AnyOf} {
					if len(choices) != 0 {
						next = &step{choices, next}
					}
				}
				for i := len(schema.AllOf) - 1; i >= 0; i-- {
					next = &step{schema.AllOf[i : i+1], next}
				}
				if schema.Ref != nil {
					next = &step{[]*jsonschema.Schema{schema.Ref}, next}
				}
				visiting[schema] = true
				shape = append(shape, schema)
				keepGoing := visit(next)
				shape = shape[:len(shape)-1]
				delete(visiting, schema)
				if !keepGoing {
					return false
				}
			}
			return true
		}
		visit(&step{choices: []*jsonschema.Schema{root}})
	}
}

type pathCollectionToken struct {
	name  string
	value string
}

func (p compiledPathParameter) acceptsStyle(parameter *v3.Parameter, kind, raw string) bool {
	style, explode := parameter.EffectiveStyle(), parameter.IsExploded()
	delimiter := ","
	switch style {
	case helpers.LabelStyle:
		value, ok := strings.CutPrefix(raw, ".")
		if !ok {
			return false
		}
		raw = value
		if explode {
			delimiter = "."
		}
	case helpers.MatrixStyle:
		value, ok := strings.CutPrefix(raw, ";")
		if !ok {
			return false
		}
		raw = value
		switch {
		case explode && (kind == helpers.Array || kind == helpers.Object):
			delimiter = ";"
		default:
			if strings.Contains(raw, ";") {
				return false
			}
			name, value, _ := strings.Cut(raw, "=")
			if unescapePathToken(name) != parameter.Name {
				return false
			}
			raw = value
		}
	}

	switch kind {
	case helpers.Array:
		parts := strings.Split(raw, delimiter)
		tokens := make([]pathCollectionToken, len(parts))
		for i, token := range parts {
			if explode && style == helpers.MatrixStyle {
				name, value, _ := strings.Cut(token, "=")
				if unescapePathToken(name) != parameter.Name {
					return false
				}
				token = value
			}
			tokens[i].value = unescapePathToken(token)
		}
		return p.acceptsCollection(kind, tokens)
	case helpers.Object:
		tokens, ok := pathObjectTokens(raw, delimiter, explode, style == helpers.MatrixStyle)
		return ok && p.acceptsCollection(kind, tokens)
	default:
		value, ok := pathScalar(unescapePathToken(raw), kind)
		return ok && p.valid(value)
	}
}

func (p compiledPathParameter) acceptsCollection(kind string, tokens []pathCollectionToken) bool {
	// shortcut: allow 128 branch backtracks and 128 extra lexical interpretations
	// per kind, revisit if Contracts need wider ambiguous paths.
	const limit = 128
	remaining := limit
	values := make([]any, len(tokens))
	valid := func() bool { return p.valid(values) }
	if kind == helpers.Object {
		object := make(map[string]any, len(tokens))
		valid = func() bool {
			for i, token := range tokens {
				object[token.name] = values[i]
			}
			return p.valid(object)
		}
	}
	tryLiterals := func(literals []any) bool {
		return slices.ContainsFunc(literals, func(literal any) bool {
			return decodePathCollectionLiteral(literal, kind, tokens, values) && valid()
		})
	}
	if p.literals != nil {
		return tryLiterals(p.literals)
	}
	for shape := range pathCollectionShapes(p.collection, kind, limit) {
		if literals := pathCollectionLiterals(shape...); literals != nil {
			if tryLiterals(literals) {
				return true
			}
		} else if acceptsPathChoices(kind, tokens, shape, values, valid, &remaining) {
			return true
		}
	}
	return false
}

// A selected branch with const or enum provides a finite set of type layouts.
func pathCollectionLiterals(shape ...*jsonschema.Schema) []any {
	for _, schema := range shape {
		if schema.Const != nil {
			return []any{*schema.Const}
		}
		if schema.Enum != nil {
			return schema.Enum.Values
		}
	}
	return nil
}

func requiredPathLiterals(schema *jsonschema.Schema, visited map[*jsonschema.Schema]bool) []any {
	if schema == nil || visited[schema] {
		return nil
	}
	visited[schema] = true
	if literals := pathCollectionLiterals(schema); literals != nil {
		return literals
	}
	if literals := requiredPathLiterals(schema.Ref, visited); literals != nil {
		return literals
	}
	for _, conjunct := range schema.AllOf {
		if literals := requiredPathLiterals(conjunct, visited); literals != nil {
			return literals
		}
	}
	return nil
}

func decodePathCollectionLiteral(literal any, kind string, tokens []pathCollectionToken, values []any) bool {
	array, _ := literal.([]any)
	object, _ := literal.(map[string]any)
	if kind == helpers.Array && len(array) != len(tokens) || kind == helpers.Object && len(object) != len(tokens) {
		return false
	}
	for i, token := range tokens {
		var hint any
		if kind == helpers.Array {
			hint = array[i]
		} else {
			hint = object[token.name]
		}
		switch hint := hint.(type) {
		case string:
			if token.value != hint {
				return false
			}
			values[i] = hint
		case bool:
			value, err := strconv.ParseBool(token.value)
			if err != nil || value != hint {
				return false
			}
			values[i] = value
		case json.Number, float64, int64:
			value, ok := pathScalar(token.value, helpers.Integer)
			if !ok {
				value, ok = pathScalar(token.value, helpers.Number)
			}
			if !ok {
				return false
			}
			values[i] = value
		default:
			return false
		}
	}
	return true
}

func acceptsPathChoices(kind string, tokens []pathCollectionToken, shape []*jsonschema.Schema, values []any, valid func() bool, remaining *int) bool {
	type ambiguity struct {
		index   int
		choices []any
		next    int
	}
	var ambiguous []ambiguity
	for i, token := range tokens {
		var constraints []*jsonschema.Schema
		for _, schema := range shape {
			if kind == helpers.Object {
				constraints = appendPathPropertySchemas(constraints, schema, token.name)
			} else if item := pathItemSchema(schema, i); item != nil {
				constraints = append(constraints, item)
			}
		}
		choices := pathScalarChoices(token.value, constraints)
		if len(choices) == 0 {
			return false
		}
		values[i] = choices[0]
		if len(choices) > 1 {
			ambiguous = append(ambiguous, ambiguity{index: i, choices: choices})
		}
	}
	if valid() {
		return true
	}
	for *remaining > 0 {
		position := len(ambiguous) - 1
		for ; position >= 0; position-- {
			item := &ambiguous[position]
			item.next = (item.next + 1) % len(item.choices)
			values[item.index] = item.choices[item.next]
			if item.next != 0 {
				break
			}
		}
		if position < 0 {
			break
		}
		*remaining -= 1
		if valid() {
			return true
		}
	}
	return false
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

func pathObjectTokens(raw, delimiter string, explode, matrix bool) ([]pathCollectionToken, bool) {
	parts := strings.Split(raw, delimiter)
	var tokens []pathCollectionToken
	seen := make(map[string]bool)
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
		if seen[key] {
			return nil, false
		}
		seen[key] = true
		tokens = append(tokens, pathCollectionToken{key, unescapePathToken(value)})
	}
	return tokens, true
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

func pathScalarChoices(value string, schemas []*jsonschema.Schema) []any {
	var choices []any
	for _, kind := range pathParameterKinds(schemas...) {
		candidate, ok := pathScalar(value, kind)
		if ok && !slices.ContainsFunc(schemas, func(schema *jsonschema.Schema) bool {
			return schema.Validate(candidate) != nil
		}) {
			choices = append(choices, candidate)
		}
	}
	return choices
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
