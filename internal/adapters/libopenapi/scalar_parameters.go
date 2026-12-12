package libopenapi

import (
	"net/http"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/jsonschema/v6"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type scalarParameterValidation struct {
	pathItem   *v3.PathItem
	schemas    []compiledScalarParameter
	queryNames map[string]bool
}

type compiledScalarParameter struct {
	parameter *v3.Parameter
	schema    *base.Schema
	compiled  *jsonschema.Schema
	kinds     []string
}

func compileScalarParameters(params []*v3.Parameter, opts *options.ValidationOptions, version float32) scalarParameterValidation {
	var result scalarParameterValidation
	for i, parameter := range params {
		if !supportsScalarStyle(parameter) {
			continue
		}
		schema := parameter.Schema.Schema()
		if schema == nil || slices.Contains(schema.Type, helpers.Array) || slices.Contains(schema.Type, helpers.Object) {
			continue
		}
		entry := compiledScalarParameter{parameter: parameter, schema: schema}
		compiled, err := schema_validation.CompileSchemaForValidation(schema, schema_validation.SchemaValidationPurposeGeneric, opts, version)
		if err == nil && compiled != nil && compiled.CompiledSchema != nil {
			entry.compiled = compiled.CompiledSchema
			entry.kinds = pathParameterKinds(entry.compiled)
			if slices.Contains(entry.kinds, helpers.Array) || slices.Contains(entry.kinds, helpers.Object) {
				continue
			}
		}
		// The pin has no null case for query, header or cookie parameters.
		// Exposing just that type retains its presence and wire checks and
		// bypasses its per-type schema checks and untyped header fallback.
		wire := *parameter
		wireSchema := *schema
		wireSchema.Type = []string{"null"}
		wire.Schema = base.CreateSchemaProxy(&wireSchema)
		params[i] = &wire
		result.schemas = append(result.schemas, entry)
	}
	if len(result.schemas) > 0 {
		result.pathItem = &v3.PathItem{Parameters: params}
	}
	if slices.ContainsFunc(result.schemas, func(entry compiledScalarParameter) bool {
		return entry.parameter.In == helpers.Query
	}) {
		result.queryNames = make(map[string]bool)
		for _, parameter := range params {
			if parameter.In == helpers.Query {
				result.queryNames[parameter.Name] = true
			}
		}
	}
	return result
}

func supportsScalarStyle(parameter *v3.Parameter) bool {
	switch parameter.In {
	case helpers.Query, helpers.Cookie:
		return parameter.Style == "" || parameter.Style == helpers.Form
	case helpers.Header:
		return parameter.Style == "" || parameter.Style == "simple"
	default:
		return false
	}
}

func (v *requestValidator) appendScalarParameterViolations(violations []validation.Violation, request *http.Request, scalars scalarParameterValidation) []validation.Violation {
	var queryValues map[string][]string
	if scalars.queryNames != nil {
		queryValues = matchingQueryValues(request, scalars.queryNames)
	}
	var cookies map[string]string
	for _, entry := range scalars.schemas {
		parameter := entry.parameter
		var invalid bool
		switch parameter.In {
		case helpers.Query:
			invalid = slices.ContainsFunc(queryValues[parameter.Name], func(value string) bool { return !entry.accepts(value) })
		case helpers.Header:
			// The pin combines repeated header field lines before checking
			// the value and treats an empty combined value as absent.
			value := strings.Join(request.Header.Values(parameter.Name), ",")
			invalid = value != "" && !entry.accepts(value)
		case helpers.Cookie:
			if cookies == nil {
				// Preserve the pin's last value when a cookie name repeats.
				cookies = make(map[string]string)
				for _, cookie := range request.Cookies() {
					cookies[cookie.Name] = cookie.Value
				}
			}
			value, present := cookies[parameter.Name]
			invalid = present && !entry.accepts(value)
		}
		if !invalid {
			continue
		}
		item := newViolation(validation.ParameterViolation, "The request parameter does not satisfy the Contract.")
		item.ParameterName, item.ParameterLocation = parameter.Name, parameter.In
		v.locations.set(&item, parameter.GoLow().GetRootNode())
		if node := schemaNode(entry.schema); v.locations.origins[node] != item.SpecFile {
			v.locations.set(&item, node)
		}
		violations = append(violations, item)
	}
	return violations
}

func matchingQueryValues(request *http.Request, names map[string]bool) map[string][]string {
	values := make(map[string][]string)
	for name, occurrences := range request.URL.Query() {
		// Match an exact declared name before interpreting brackets, just as
		// the wire validator does when it determines whether a value is present.
		if !names[name] {
			if baseName, _, ok := helpers.ParseDeepObjectKey(name); ok {
				name = baseName
			}
		}
		values[name] = append(values[name], occurrences...)
	}
	return values
}

func (p compiledScalarParameter) accepts(value string) bool {
	for _, kind := range p.kinds {
		if candidate, decoded := pathScalar(value, kind); decoded && p.compiled.Validate(candidate.value) == nil {
			return true
		}
	}
	return false
}
