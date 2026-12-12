package libopenapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/validation"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type namedParameterValidation struct {
	pathItem     *v3.PathItem
	schemas      map[string][]compiledNamedParameter
	queryNames   map[string]bool // declared query names and whether they use the compiled schema
	queryObjects int
}

type compiledNamedParameter struct {
	parameter       *v3.Parameter
	schema          *base.Schema
	array           bool
	queryObject     func(string) bool
	validateContent func(string) (any, error)
	compiledParameterSchema
}

func compileNamedParameters(params []*v3.Parameter, decoders *content.Registry, opts *options.ValidationOptions, version float32) namedParameterValidation {
	result := namedParameterValidation{schemas: make(map[string][]compiledNamedParameter)}
	var exactQueryNames []string
	for i, parameter := range params {
		if parameter.Schema == nil && parameter.In != helpers.Path {
			schema, validate := compileParameterContent(parameter, decoders, opts, version)
			if validate != nil {
				// Keep the name visible for exact query matching while the
				// adapter handles presence, media decoding, and validation.
				params[i] = &v3.Parameter{Name: parameter.Name, In: parameter.In}
				if parameter.In == helpers.Query {
					exactQueryNames = append(exactQueryNames, parameter.Name)
				}
				result.schemas[parameter.In] = append(result.schemas[parameter.In], compiledNamedParameter{
					parameter: parameter, schema: schema, validateContent: validate,
				})
			}
			continue
		}
		if !supportsNamedStyle(parameter, true) {
			continue
		}
		schema := parameter.Schema.Schema()
		if schema == nil {
			continue
		}
		compiled := compileParameterSchema(schema, opts, version)
		object := slices.Contains(schema.Type, helpers.Object) || slices.Contains(compiled.kinds, helpers.Object)
		if parameter.In == helpers.Query && parameter.IsDefaultFormEncoding() && object {
			// The native validator consumes the whole query for this object
			// and exits its parameter loop. Retain the name for its siblings.
			params[i] = &v3.Parameter{Name: parameter.Name, In: parameter.In}
			exactQueryNames = append(exactQueryNames, parameter.Name)
			result.queryObjects++
			result.schemas[parameter.In] = append(result.schemas[parameter.In], compiledNamedParameter{
				parameter: parameter, schema: schema, queryObject: compiled.queryObjectMemberMatcher(),
				compiledParameterSchema: compiled,
			})
			continue
		}
		array := slices.Contains(schema.Type, helpers.Array) || slices.Contains(compiled.kinds, helpers.Array)
		if object || !supportsNamedStyle(parameter, array) {
			continue
		}
		// The pin has no null case for query, header or cookie parameters.
		// Exposing just that type retains its presence and wire checks and
		// bypasses its per-type schema checks and untyped header fallback.
		wire := *parameter
		wireSchema := *schema
		wireSchema.Type = []string{"null"}
		wire.Schema = base.CreateSchemaProxy(&wireSchema)
		if parameter.In == helpers.Query {
			exactQueryNames = append(exactQueryNames, parameter.Name)
			if parameter.Explode == nil && parameter.IsDefaultFormEncoding() {
				// The pin consults the explicit flag for form delimiter
				// and raw reserved-character checks.
				explode := true
				wire.Explode = &explode
			}
		}
		params[i] = &wire
		result.schemas[parameter.In] = append(result.schemas[parameter.In], compiledNamedParameter{
			parameter: parameter, schema: schema, array: array, compiledParameterSchema: compiled,
		})
	}
	if len(result.schemas) > 0 {
		result.pathItem = &v3.PathItem{Parameters: params}
	}
	if len(exactQueryNames) > 0 {
		result.queryNames = make(map[string]bool)
		for _, parameter := range params {
			if parameter.In == helpers.Query {
				result.queryNames[parameter.Name] = false
			}
		}
		for _, name := range exactQueryNames {
			result.queryNames[name] = true
		}
	}
	return result
}

func supportsNamedStyle(parameter *v3.Parameter, array bool) bool {
	style := parameter.EffectiveStyle()
	switch parameter.In {
	case helpers.Query:
		return style == helpers.Form || array && (style == helpers.PipeDelimited || style == helpers.SpaceDelimited)
	case helpers.Cookie:
		return style == helpers.Form
	case helpers.Header:
		return style == "simple"
	default:
		return false
	}
}

func (p namedParameterValidation) queryValues(request *http.Request) url.Values {
	if len(p.queryNames) == 0 {
		return nil
	}
	return request.URL.Query()
}

func (p namedParameterValidation) queryWirePathItem(queryValues url.Values) *v3.PathItem {
	var aliases []*v3.Parameter
	for name := range queryValues {
		if _, declared := p.queryNames[name]; declared {
			continue
		}
		// The pin falls back to deepObject syntax for undeclared bracketed
		// keys even when the base parameter takes one exact name. Mark those
		// keys as schema-less for this request so they cannot satisfy or
		// invalidate the named parameter's wire checks.
		if baseName, _, bracketed := helpers.ParseDeepObjectKey(name); bracketed && p.queryNames[baseName] {
			aliases = append(aliases, &v3.Parameter{Name: name, In: helpers.Query})
		}
	}
	if len(aliases) == 0 {
		return p.pathItem
	}
	wire := *p.pathItem
	wire.Parameters = slices.Concat(wire.Parameters, aliases)
	return &wire
}

func (p namedParameterValidation) acceptsExplodedQueryObject(ctx context.Context, entry compiledNamedParameter, queryValues url.Values, rawQuery map[string][]string) bool {
	var tokens []pathCollectionToken
	for name, values := range queryValues {
		if ctx.Err() != nil {
			return false
		}
		if _, declared := p.queryNames[name]; declared && name != entry.parameter.Name {
			continue
		}
		if base, _, bracketed := helpers.ParseDeepObjectKey(name); bracketed {
			if _, declared := p.queryNames[base]; declared {
				continue
			}
		}
		// Named properties and patterns distinguish unprefixed keys when
		// the Operation declares multiple exploded objects.
		if p.queryObjects > 1 && !entry.queryObject(name) {
			continue
		}
		if !entry.parameter.AllowReserved && slices.ContainsFunc(rawQuery[name], hasRawQueryReservedCharacter) {
			return false
		}
		tokens = append(tokens, pathCollectionToken{name: name, value: values[0]})
	}
	if len(tokens) == 0 {
		return entry.parameter.Required == nil || !*entry.parameter.Required
	}
	return entry.acceptsCollection(ctx, helpers.Object, tokens)
}

func hasRawQueryReservedCharacter(value string) bool {
	// Raw '+' encodes a space in form values. Percent escapes do not
	// contain any literal reserved character.
	return strings.ContainsAny(value, ":/?#[]@!$&'()*,;=")
}

func (v *requestValidator) appendNamedParameterViolations(violations []validation.Violation, request *http.Request, params namedParameterValidation, location string, queryValues url.Values) []validation.Violation {
	ctx := request.Context()
	var rawQuery map[string][]string
	var cookies map[string][]string
	for _, entry := range params.schemas[location] {
		if ctx.Err() != nil {
			return nil
		}
		parameter := entry.parameter
		if entry.queryObject != nil {
			if !parameter.AllowReserved && rawQuery == nil {
				rawQuery = helpers.ExtractRawQueryValues(request.URL.RawQuery)
			}
			if !params.acceptsExplodedQueryObject(ctx, entry, queryValues, rawQuery) {
				violations = append(violations, v.parameterViolation(parameter, entry.schema))
			}
			continue
		}
		var values, items []string
		switch parameter.In {
		case helpers.Query:
			values = queryValues[parameter.Name]
			if len(values) != 0 && entry.array {
				if parameter.EffectiveStyle() == helpers.Form && !parameter.IsDefaultFormEncoding() && rawQuery == nil {
					rawQuery = helpers.ExtractRawQueryValues(request.URL.RawQuery)
				}
				items = queryArrayItems(parameter, values, rawQuery[parameter.Name])
			}
		case helpers.Header:
			// The pin combines repeated header field lines and treats an
			// empty combined value as absent.
			lines := request.Header.Values(parameter.Name)
			if value := strings.Join(lines, ","); value != "" || entry.validateContent != nil && len(lines) > 0 {
				values = []string{value}
				if entry.array {
					items = strings.Split(value, ",")
				}
			}
		case helpers.Cookie:
			if cookies == nil {
				cookies = make(map[string][]string)
				for _, cookie := range request.Cookies() {
					cookies[cookie.Name] = append(cookies[cookie.Name], cookie.Value)
				}
			}
			if occurrences := cookies[parameter.Name]; len(occurrences) > 0 {
				// Keep the pin's last value for a scalar or packed cookie.
				values = occurrences[len(occurrences)-1:]
				if entry.validateContent != nil {
					values = occurrences
				}
				if entry.array {
					items = occurrences
					if !parameter.EffectiveExplode() {
						items = strings.Split(values[0], ",")
					}
				}
			}
		}
		var invalid bool
		switch {
		case len(values) == 0:
			// Native validation still checks presence for schema-based names.
			invalid = entry.validateContent != nil && parameter.Required != nil && *parameter.Required
		case entry.validateContent != nil:
			for _, raw := range values {
				value, err := entry.validateContent(raw)
				if err != nil {
					violations = append(violations, v.contentParameterViolation(parameter, entry.schema, value, err))
					break
				}
			}
		default:
			invalid = !entry.accepts(ctx, values, items)
		}
		if invalid {
			violations = append(violations, v.parameterViolation(parameter, entry.schema))
		}
	}
	return violations
}

func queryArrayItems(parameter *v3.Parameter, values, raw []string) []string {
	style := parameter.EffectiveStyle()
	if style != helpers.Form {
		// The encoded pipe and space are the delimiters for these styles.
		var items []string
		for _, value := range values {
			items = append(items, helpers.ExplodeQueryValue(value, style)...)
		}
		return items
	}
	if parameter.IsDefaultFormEncoding() {
		return values
	}
	if len(raw) != 1 {
		return nil
	}
	// Split before unescaping so an encoded comma remains part of its item.
	items := strings.Split(raw[0], ",")
	for i, item := range items {
		decoded, err := url.QueryUnescape(item)
		if err != nil {
			return nil
		}
		items[i] = decoded
	}
	return items
}

func (p compiledNamedParameter) accepts(ctx context.Context, values, items []string) bool {
	if items != nil {
		tokens := make([]pathCollectionToken, len(items))
		for i, item := range items {
			tokens[i].value = item
		}
		if p.acceptsCollection(ctx, helpers.Array, tokens) {
			return true
		}
	}
	return !slices.ContainsFunc(values, func(value string) bool {
		for _, kind := range p.kinds {
			if candidate, decoded := pathScalar(value, kind); decoded && p.valid(candidate.value) {
				return false
			}
		}
		return true
	})
}

func (v *requestValidator) parameterViolation(parameter *v3.Parameter, schema *base.Schema) validation.Violation {
	item := newViolation(validation.ParameterViolation, "The request parameter does not satisfy the Contract.")
	item.ParameterName, item.ParameterLocation = parameter.Name, parameter.In
	v.locations.set(&item, parameter.GoLow().GetRootNode())
	if node := schemaNode(schema); v.locations.origins[node] != item.SpecFile {
		v.locations.set(&item, node)
	}
	return item
}
