package libopenapi

import (
	"net/http"
	"slices"

	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/jsonschema/v6"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type queryParameterValidation struct {
	pathItem *v3.PathItem
	schemas  []compiledQueryParameter
	names    map[string]bool
}

type compiledQueryParameter struct {
	parameter *v3.Parameter
	schema    *base.Schema
	compiled  *jsonschema.Schema
	kinds     []string
}

func compileQueryParameters(params []*v3.Parameter, opts *options.ValidationOptions, version float32) queryParameterValidation {
	var result queryParameterValidation
	for i, parameter := range params {
		if parameter.In != helpers.Query || (parameter.Style != "" && parameter.Style != helpers.Form) {
			continue
		}
		schema := parameter.Schema.Schema()
		if schema == nil || (len(schema.Type) < 2 && len(schema.AllOf)+len(schema.AnyOf)+len(schema.OneOf) == 0) ||
			slices.Contains(schema.Type, helpers.Array) || slices.Contains(schema.Type, helpers.Object) {
			continue
		}
		entry := compiledQueryParameter{parameter: parameter, schema: schema}
		compiled, err := schema_validation.CompileSchemaForValidation(schema, schema_validation.SchemaValidationPurposeGeneric, opts, version)
		if err == nil && compiled != nil && compiled.CompiledSchema != nil {
			entry.compiled = compiled.CompiledSchema
			entry.kinds = pathParameterKinds(entry.compiled)
			if slices.Contains(entry.kinds, helpers.Array) || slices.Contains(entry.kinds, helpers.Object) {
				continue
			}
		}
		// The pin checks each declared type separately and skips the schema
		// when there is no top-level type. Keep its wire and presence checks
		// by giving them a private parameter with no high-level types. Keep
		// the low-level schema used by the pin's renderer and diagnostics.
		wire := *parameter
		wireSchema := *schema
		wireSchema.Type = nil
		wire.Schema = base.CreateSchemaProxy(&wireSchema)
		params[i] = &wire
		result.schemas = append(result.schemas, entry)
	}
	if len(result.schemas) > 0 {
		result.pathItem = &v3.PathItem{Parameters: params}
		result.names = make(map[string]bool)
		for _, parameter := range params {
			if parameter.In == helpers.Query {
				result.names[parameter.Name] = true
			}
		}
	}
	return result
}

func (v *requestValidator) appendQuerySchemaViolations(violations []validation.Violation, request *http.Request, query queryParameterValidation) []validation.Violation {
	if len(query.schemas) == 0 {
		return violations
	}
	values := make(map[string][]string)
	for name, occurrences := range request.URL.Query() {
		// Match an exact declared name before interpreting brackets, just as
		// the wire validator does when it determines whether a value is present.
		if !query.names[name] {
			if baseName, _, ok := helpers.ParseDeepObjectKey(name); ok {
				name = baseName
			}
		}
		values[name] = append(values[name], occurrences...)
	}
	for _, entry := range query.schemas {
		if !slices.ContainsFunc(values[entry.parameter.Name], func(value string) bool { return !entry.accepts(value) }) {
			continue
		}
		item := newViolation(validation.ParameterViolation, "The request parameter does not satisfy the Contract.")
		item.ParameterName, item.ParameterLocation = entry.parameter.Name, helpers.Query
		v.locations.set(&item, entry.parameter.GoLow().GetRootNode())
		if node := schemaNode(entry.schema); v.locations.origins[node] != "" {
			v.locations.set(&item, node)
		}
		violations = append(violations, item)
	}
	return violations
}

func (p compiledQueryParameter) accepts(value string) bool {
	for _, kind := range p.kinds {
		if candidate, decoded := pathScalar(value, kind); decoded && p.compiled.Validate(candidate.value) == nil {
			return true
		}
	}
	return false
}
