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
	"github.com/pb33f/libopenapi-validator/parameters"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type namedParameterValidation struct {
	pathItem     *v3.PathItem
	schemas      map[string][]compiledNamedParameter
	queryNames   map[string]bool // declared query names and whether they use the compiled schema
	cookieNames  map[string]bool
	queryObjects int
}

type compiledNamedParameter struct {
	parameter       *v3.Parameter
	schema          *base.Schema
	array           bool
	objectMember    func(string) bool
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
		deepObject := parameter.In == helpers.Query && parameter.EffectiveStyle() == helpers.DeepObject
		if !deepObject && !supportsNamedStyle(parameter, true) {
			continue
		}
		schema := parameter.Schema.Schema()
		if schema == nil {
			continue
		}
		compiled := compileParameterSchema(schema, opts, version, deepObject && len(schema.Type) == 0)
		object := slices.Contains(schema.Type, helpers.Object) || slices.Contains(compiled.kinds, helpers.Object)
		array := slices.Contains(schema.Type, helpers.Array) || slices.Contains(compiled.kinds, helpers.Array)
		if object {
			// This adapter owns object decoding and validates the same typed
			// instance against schema constraints and request direction.
			params[i] = &v3.Parameter{Name: parameter.Name, In: parameter.In}
			if parameter.In == helpers.Query {
				if !deepObject {
					exactQueryNames = append(exactQueryNames, parameter.Name)
				}
				if parameter.IsDefaultFormEncoding() {
					result.queryObjects++
				}
			}
			if parameter.In == helpers.Cookie && parameter.EffectiveExplode() && result.cookieNames == nil {
				result.cookieNames = make(map[string]bool)
			}
			result.schemas[parameter.In] = append(result.schemas[parameter.In], compiledNamedParameter{
				parameter: parameter, schema: schema, array: array, objectMember: compiled.queryObjectMemberMatcher(),
				compiledParameterSchema: compiled,
			})
			continue
		}
		if !supportsNamedStyle(parameter, array) {
			continue
		}
		// The pin has no null case for query, header or cookie parameters.
		// Exposing just that type bypasses its per-type schema checks and
		// untyped header fallback while retaining query and cookie wire checks.
		wire := *parameter
		wireSchema := *schema
		wireSchema.Type = []string{"null"}
		wire.Schema = base.CreateSchemaProxy(&wireSchema)
		if parameter.In == helpers.Header {
			// The native required check treats a single empty field as missing.
			wire.Required = nil
		}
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
	if len(exactQueryNames) > 0 || len(result.schemas[helpers.Query]) > 0 {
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
	if result.cookieNames != nil {
		for _, parameter := range params {
			if parameter.In == helpers.Cookie {
				result.cookieNames[parameter.Name] = true
			}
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

func (p namedParameterValidation) acceptsExplodedQueryObject(ctx context.Context, entry compiledNamedParameter, queryValues url.Values, rawQuery map[string][]string, checks parameterChecks) bool {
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
		if p.queryObjects > 1 && !entry.objectMember(name) {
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
	return entry.acceptsCollection(ctx, helpers.Object, tokens, checks)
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
		var finding, collectionFinding validation.Violation
		checks := v.parameterChecks(parameter, entry.schema, &finding, &collectionFinding)
		if entry.objectMember != nil && location == helpers.Query && parameter.IsDefaultFormEncoding() {
			if !parameter.AllowReserved && rawQuery == nil {
				rawQuery = helpers.ExtractRawQueryValues(request.URL.RawQuery)
			}
			var failures []error
			if values := queryValues[parameter.Name]; len(values) > 0 {
				if parameter.AllowReserved || !slices.ContainsFunc(rawQuery[parameter.Name], hasRawQueryReservedCharacter) {
					var items []string
					if entry.array {
						items = values // exploded form arrays use one occurrence per item
					}
					var valid bool
					valid, failures = entry.checkSchema(ctx, values, items, checks)
					if valid {
						continue
					}
				}
				// A mixed schema's exact key belongs to the object alternative
				// only if the schema identifies it as an object property.
				if entry.namedFormAlternative && !entry.objectMember(parameter.Name) {
					violations = append(violations, v.parameterSchemaViolation(parameter, entry.schema, failures, finding, collectionFinding))
					continue
				}
			}
			if !params.acceptsExplodedQueryObject(ctx, entry, queryValues, rawQuery, checks) {
				violations = append(violations, v.parameterSchemaViolation(parameter, entry.schema, failures, finding, collectionFinding))
			}
			continue
		}
		var values, items []string
		switch parameter.In {
		case helpers.Query:
			values = queryValues[parameter.Name]
			packedForm := parameter.EffectiveStyle() == helpers.Form && !parameter.IsDefaultFormEncoding()
			if rawQuery == nil && (entry.objectMember != nil || packedForm && entry.array && len(values) != 0) {
				rawQuery = helpers.ExtractRawQueryValues(request.URL.RawQuery)
			}
			if len(values) != 0 && (entry.array || entry.objectMember != nil) && parameter.EffectiveStyle() != helpers.DeepObject {
				items = queryArrayItems(parameter, values, rawQuery[parameter.Name])
			}
		case helpers.Header:
			// Repeated field lines form one comma-separated value. An empty
			// line still represents a present header field.
			if lines := request.Header.Values(parameter.Name); len(lines) > 0 {
				value := strings.Join(lines, ",")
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
		switch {
		case entry.objectMember != nil:
			if valid, failures := params.checkObjectParameter(ctx, entry, values, items, queryValues, rawQuery, cookies, checks); !valid {
				violations = append(violations, v.parameterSchemaViolation(parameter, entry.schema, failures, finding, collectionFinding))
			}
		case len(values) == 0:
			// Native validation checks presence for schema-based query and cookie parameters.
			if (entry.validateContent != nil || location == helpers.Header) && parameter.Required != nil && *parameter.Required {
				violations = append(violations, v.parameterViolation(parameter, entry.schema))
			}
		case entry.validateContent != nil:
			for _, raw := range values {
				value, err := entry.validateContent(raw)
				before := len(violations)
				violations = v.appendContentParameterViolations(violations, parameter, entry.schema, value, err)
				if len(violations) > before {
					break
				}
			}
		default:
			if valid, failures := entry.checkSchema(ctx, values, items, checks); !valid {
				violations = append(violations, v.parameterSchemaViolation(parameter, entry.schema, failures, finding, collectionFinding))
			}
		}
	}
	return violations
}

func (p namedParameterValidation) checkObjectParameter(ctx context.Context, entry compiledNamedParameter, values, items []string,
	queryValues url.Values, rawQuery, cookies map[string][]string, checks parameterChecks,
) (bool, []error) {
	parameter := entry.parameter
	var queryFields []*helpers.QueryParam
	if parameter.In == helpers.Query {
		queryFields = p.objectQueryFields(parameter, queryValues, rawQuery)
		if len(parameters.ValidateQueryParamStyle(parameter, queryFields)) != 0 {
			return false, nil
		}
		if parameter.IsExploded() && !parameter.AllowReserved {
			for _, field := range queryFields {
				if slices.ContainsFunc(field.RawValues, hasRawQueryReservedCharacter) {
					return false, nil
				}
			}
		}
	}
	var failures []error
	if len(values) > 0 && entry.namedFormAlternative {
		var arrayItems []string
		if entry.array {
			arrayItems = items
		}
		var valid bool
		valid, failures = entry.checkSchema(ctx, values, arrayItems, checks)
		if valid {
			return true, nil
		}
	}
	if parameter.In == helpers.Query && parameter.EffectiveStyle() == helpers.DeepObject && len(queryFields) != 0 {
		if !slices.ContainsFunc(queryFields, func(field *helpers.QueryParam) bool {
			return len(field.PropertyPath) != 1 || helpers.DeepObjectAllowsMultipleValues(entry.schema, field)
		}) {
			tokens := make([]pathCollectionToken, len(queryFields))
			for i, field := range queryFields {
				tokens[i] = pathCollectionToken{name: field.Property, value: field.Values[0]}
			}
			var decoded bool
			flatChecks := checks
			flatChecks.direction = func(instance any) bool {
				decoded = true
				return checks.direction(instance)
			}
			valid := entry.acceptsCollection(ctx, helpers.Object, tokens, flatChecks)
			// A schema-valid decoding still has to pass directional validation.
			if decoded {
				return valid, failures
			}
		}
		decoded := helpers.ConstructParamMapFromDeepObjectEncoding(queryFields, entry.schema)
		if instance, ok := decoded[parameter.Name].(map[string]any); ok && entry.validate != nil {
			if err := entry.validate(instance); err != nil {
				return false, append(failures, err)
			}
			return checks.direction(instance), failures
		}
		return false, failures
	}
	if parameter.In == helpers.Cookie && parameter.EffectiveExplode() {
		var tokens []pathCollectionToken
		for name, members := range cookies {
			if !p.cookieNames[name] && entry.objectMember(name) {
				tokens = append(tokens, pathCollectionToken{name: name, value: members[len(members)-1]})
			}
		}
		if len(tokens) > 0 {
			return entry.acceptsCollection(ctx, helpers.Object, tokens, checks), failures
		}
	}
	if len(values) == 0 {
		return parameter.Required == nil || !*parameter.Required, failures
	}
	explode := parameter.In == helpers.Header && parameter.EffectiveExplode()
	if parameter.In != helpers.Query {
		items = strings.Split(values[0], ",")
	}
	tokens, valid := objectTokens(items, explode, false, nil)
	return valid && len(tokens) != 0 && entry.acceptsCollection(ctx, helpers.Object, tokens, checks), failures
}

func (p namedParameterValidation) objectQueryFields(parameter *v3.Parameter, values url.Values, raw map[string][]string) []*helpers.QueryParam {
	var fields []*helpers.QueryParam
	if entries := values[parameter.Name]; len(entries) > 0 {
		fields = append(fields, &helpers.QueryParam{Key: parameter.Name, Values: entries, RawValues: raw[parameter.Name]})
	}
	if parameter.EffectiveStyle() != helpers.DeepObject {
		return fields
	}
	for name, entries := range values {
		if _, declared := p.queryNames[name]; declared {
			continue
		}
		base, path, ok := helpers.ParseDeepObjectKey(name)
		if ok && base == parameter.Name {
			fields = append(fields, &helpers.QueryParam{
				Key: base, Property: path[0], PropertyPath: path, Values: entries, RawValues: raw[name],
			})
		}
	}
	return fields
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

func (p compiledNamedParameter) checkSchema(ctx context.Context, values, items []string, checks parameterChecks) (bool, []error) {
	if p.validate == nil {
		return false, nil
	}
	if items != nil {
		tokens := make([]pathCollectionToken, len(items))
		for i, item := range items {
			tokens[i].value = item
		}
		if p.acceptsCollection(ctx, helpers.Array, tokens, checks) {
			return true, nil
		}
	}
	for _, value := range values {
		if valid, failures := p.checkScalar(value); !valid {
			return false, failures
		}
	}
	return true, nil
}

func (p compiledNamedParameter) checkScalar(value string) (bool, []error) {
	var failures []error
	for _, kind := range p.kinds {
		if candidate, decoded := pathScalar(value, kind); decoded {
			err := p.validate(candidate.value)
			if err == nil {
				return true, nil
			}
			failures = append(failures, err)
		}
	}
	return false, failures
}

func (v *requestValidator) parameterSchemaViolation(parameter *v3.Parameter, schema *base.Schema, failures []error, finding, collectionFinding validation.Violation) validation.Violation {
	if finding.Kind != "" {
		return finding
	}
	if collectionFinding.Kind != "" {
		return collectionFinding
	}
	item := v.parameterViolation(parameter, schema)
	for _, failure := range failures {
		if node := v.locations.parameterSchemaFailure(schema, requestBodyInstance{}, failure, true, ""); node != nil {
			v.locations.set(&item, node)
			break
		}
	}
	return item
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
