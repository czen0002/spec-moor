package libopenapi

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonschema/v6"
	native "github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

func (v *requestValidator) requestBodyViolations(body *v3.RequestBody, media *v3.MediaType, failures []*native.ValidationError, data requestBodyInstance) []validation.Violation {
	if len(failures) == 0 {
		return nil
	}
	var schema *base.Schema
	if media != nil {
		schema = media.Schema.Schema()
	}

	var violations []validation.Violation
	for _, failure := range failures {
		if failure.ValidationType == helpers.RequestBodyValidation && failure.ValidationSubType == helpers.RequestBodyContentType {
			item := newViolation(validation.MediaTypeViolation, "The request media type is unsupported.")
			v.locations.set(&item, body.GoLow().Content.KeyNode)
			violations = append(violations, item)
			continue
		}
		violations = append(violations, v.bodyViolations(schema, failure, data)...)
	}
	return violations
}

func newViolation(kind validation.ViolationKind, reason string) validation.Violation {
	return validation.Violation{Kind: kind, Direction: validation.InboundDirection, Reason: reason}
}

func (v *requestValidator) appendParameterViolations(violations []validation.Violation, params []*v3.Parameter, location string, failures []*native.ValidationError) []validation.Violation {
	for _, failure := range failures {
		item := newViolation(validation.ParameterViolation, "The request parameter does not satisfy the Contract.")
		item.ParameterLocation = location
		for _, parameter := range params {
			if parameter.In == location && (parameter.Name == failure.ParameterName ||
				(location == helpers.Header && strings.EqualFold(parameter.Name, failure.ParameterName))) {
				item.ParameterName = parameter.Name
				v.locations.set(&item, parameter.GoLow().GetRootNode())
				break
			}
		}
		violations = append(violations, item)
	}
	return violations
}

func (v *requestValidator) bodyViolations(schema *base.Schema, failure *native.ValidationError, data requestBodyInstance) []validation.Violation {
	// The pin attaches the original error tree to every entry of the flattened report.
	for _, entry := range failure.SchemaValidationErrors {
		if native := entry.OriginalJsonSchemaError; native != nil {
			findings := v.schemaBodyViolations(schema, native, data, validation.InboundDirection)
			if len(findings) > 0 {
				return findings
			}
			break
		}
	}
	item := newViolation(validation.BodyViolation, "The request body does not satisfy the Contract.")
	item.Pointer = bodyPointer(nil)
	v.locations.set(&item, schemaNode(schema))
	return []validation.Violation{item}
}

func (v *requestValidator) schemaBodyViolations(schema *base.Schema, err error, data requestBodyInstance, direction string) []validation.Violation {
	var native *jsonschema.ValidationError
	if !errors.As(err, &native) {
		return nil
	}
	var views map[*base.Schema]*base.Schema
	if direction == validation.OutboundDirection {
		views = v.responseSchemas.semantic
	}
	var findings []validation.Violation
	for _, unit := range helpers.FlattenSchemaOutputErrors(native.DetailedOutput()) {
		if len(unit.Errors) > 0 || unit.KeywordLocation == "" {
			continue
		}
		item := validation.Violation{
			Kind: validation.BodyViolation, Direction: direction, Reason: safeKeywordReason(unit.Error.Kind.KeywordPath()),
		}
		safePath, child := safeInstanceLocation(schema, pointerSegments(unit.InstanceLocation), data, views)
		item.Pointer = bodyPointer(safePath)
		v.locations.set(&item, v.locations.schemaFailure(schema, child, native.SchemaURL, unit))
		findings = append(findings, item)
	}
	return findings
}

func (v *requestValidator) contentParameterViolation(parameter *v3.Parameter, schema *base.Schema, value any, err error) validation.Violation {
	item := v.parameterViolation(parameter, schema)
	v.locations.set(&item, v.locations.parameterSchemaFailure(schema, requestBodyInstance{value: value, decoded: true}, err, false, ""))
	return item
}

type parameterChecks struct {
	direction           func(any) bool
	collectionCandidate func(any) bool
	collectionFailure   func(any, error)
}

func (v *requestValidator) parameterChecks(parameter *v3.Parameter, schema *base.Schema, finding, collectionFinding *validation.Violation) parameterChecks {
	checks := parameterChecks{direction: v.parameterDirection(parameter, schema, finding)}
	if len(v.locations.files) < 2 {
		return checks
	}
	declarationFile := v.locations.origins[parameter.GoLow().GetRootNode()]
	checks.collectionFailure = func(value any, err error) {
		if collectionFinding.Kind != "" {
			return
		}
		data := requestBodyInstance{value: value, decoded: true}
		if node := v.locations.parameterSchemaFailure(schema, data, err, false, declarationFile); node != nil {
			*collectionFinding = v.parameterViolation(parameter, schema)
			v.locations.set(collectionFinding, node)
		}
	}
	return checks
}

func (l sourceLocations) parameterSchemaFailure(schema *base.Schema, data requestBodyInstance, err error, skipType bool, declarationFile string) *yaml.Node {
	var failure *jsonschema.ValidationError
	if !errors.As(err, &failure) {
		return nil
	}
	var fallback *yaml.Node
	for _, unit := range helpers.FlattenSchemaOutputErrors(failure.DetailedOutput()) {
		if len(unit.Errors) > 0 || unit.KeywordLocation == "" {
			continue
		}
		// A type mismatch in a scalar interpretation can come from an
		// alternative that the wire value could not represent.
		if skipType && slices.Equal(unit.Error.Kind.KeywordPath(), []string{"type"}) {
			continue
		}
		_, child := safeInstanceLocation(schema, pointerSegments(unit.InstanceLocation), data, nil)
		node := l.schemaFailure(schema, child, failure.SchemaURL, unit)
		if file := l.origins[node]; file != "" {
			if file != declarationFile {
				return node
			}
			if fallback == nil {
				fallback = node
			}
		}
	}
	return fallback
}

func (l sourceLocations) schemaFailure(schema, child *base.Schema, rootURL string, unit jsonschema.OutputUnit) *yaml.Node {
	location := l.keyword(unit.AbsoluteKeywordLocation, nil)
	if unit.AbsoluteKeywordLocation == "" {
		location = l.keyword(rootURL, pointerSegments(unit.KeywordLocation))
	}
	if location == nil {
		path := pointerSegments(unit.KeywordLocation)
		location = followNode(schemaNode(schema), path)
		if location == nil {
			location = composedSchemaKeyword(schema, path)
		}
	}
	if location == nil {
		location = followNode(schemaNode(child), unit.Error.Kind.KeywordPath())
	}
	if location == nil {
		location = schemaNode(child)
	}
	return location
}

// The compiler can inline a referenced composition branch and report only its
// position in the compiled schema. Follow that position in the resolved model.
func composedSchemaKeyword(schema *base.Schema, path []string) *yaml.Node {
	root := schema
	for schema != nil && len(path) > 2 {
		var branches []*base.SchemaProxy
		switch path[0] {
		case "allOf":
			branches = schema.AllOf
		case "anyOf":
			branches = schema.AnyOf
		case "oneOf":
			branches = schema.OneOf
		}
		index, err := strconv.Atoi(path[1])
		if err != nil || index < 0 || index >= len(branches) {
			break
		}
		schema = branches[index].Schema()
		path = path[2:]
	}
	if schema == root {
		return nil
	}
	parent := followNode(schemaNode(schema), path[:len(path)-1])
	if parent != nil && parent.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(parent.Content); i += 2 {
			if key := parent.Content[i]; key.Value == path[len(path)-1] {
				return key
			}
		}
	}
	return nil
}

func safeKeywordReason(keyword []string) string {
	if len(keyword) > 0 {
		switch keyword[0] {
		case "type":
			return "The value has an invalid type."
		case "format":
			return "The value has an invalid format."
		case "required":
			return "A required property is missing."
		case "additionalProperties", "unevaluatedProperties":
			return "The object contains a property the Contract does not permit."
		case "pattern":
			return "The value does not match the required pattern."
		case "enum", "const":
			return "The value is outside the choices allowed by the Contract."
		}
	}
	return "The value does not satisfy the Contract."
}

func bodyPointer(segments []string) *string {
	var pointer strings.Builder
	for _, segment := range segments {
		pointer.WriteByte('/')
		pointer.WriteString(pointerEscapes.Replace(segment))
	}
	result := pointer.String()
	return &result
}

// Preserve declared properties and array indexes. Dynamic object names can
// contain credentials, so stop at the last location the Contract can name.
func safeInstanceLocation(schema *base.Schema, path []string, data requestBodyInstance, views map[*base.Schema]*base.Schema) ([]string, *base.Schema) {
	candidates := []*base.Schema{schema}
	for i, segment := range path {
		array, isArray := data.value.([]any)
		arrayIndex := -1
		if isArray || !data.decoded && schema != nil && slices.Equal(schema.Type, []string{"array"}) {
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || strconv.Itoa(index) != segment || isArray && index >= len(array) {
				return path[:i], schema
			}
			arrayIndex = index
		}
		var children []*base.Schema
		visited := make(map[*base.Schema]bool)
		for _, candidate := range candidates {
			children = appendInstanceChildren(children, candidate, segment, arrayIndex, visited, views)
		}
		if len(children) == 0 {
			return path[:i], schema
		}
		// A branch can add constraints inside a property declared by the
		// parent schema. Keep both children for the next segment.
		candidates = children
		schema = children[0]
		if isArray {
			data.value = array[arrayIndex]
		} else if object, ok := data.value.(map[string]any); ok {
			data.value = object[segment]
		}
	}
	return path, schema
}

func appendInstanceChildren(children []*base.Schema, schema *base.Schema, segment string, arrayIndex int, visited map[*base.Schema]bool, views map[*base.Schema]*base.Schema) []*base.Schema {
	schema = semanticSchema(views, schema)
	if schema == nil || visited[schema] {
		return children
	}
	visited[schema] = true
	if arrayIndex >= 0 {
		if arrayIndex < len(schema.PrefixItems) {
			children = append(children, schema.PrefixItems[arrayIndex].Schema())
		} else if schema.Items != nil && schema.Items.IsA() {
			children = append(children, schema.Items.A.Schema())
		}
		// These applicators can declare properties for the same index.
		if schema.Contains != nil {
			children = append(children, schema.Contains.Schema())
		}
		if schema.UnevaluatedItems != nil {
			children = append(children, schema.UnevaluatedItems.Schema())
		}
	} else if schema.Properties != nil {
		if property := schema.Properties.GetOrZero(segment); property != nil {
			children = append(children, property.Schema())
		}
	}

	for _, alternatives := range [][]*base.SchemaProxy{schema.AllOf, schema.AnyOf, schema.OneOf, {schema.Then, schema.Else}} {
		for _, alternative := range alternatives {
			children = appendInstanceChildren(children, alternative.Schema(), segment, arrayIndex, visited, views)
		}
	}
	for _, dependency := range schema.DependentSchemas.FromOldest() {
		children = appendInstanceChildren(children, dependency.Schema(), segment, arrayIndex, visited, views)
	}
	return children
}
