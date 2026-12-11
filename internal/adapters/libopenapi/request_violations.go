package libopenapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/validation"
	native "github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

func (v *requestValidator) requestViolations(request *http.Request, path *v3.PathItem, failures []*native.ValidationError) []validation.Violation {
	if len(failures) == 0 {
		return nil
	}
	op := helpers.ExtractOperation(request, path)
	params := helpers.ExtractParamsForOperation(request, path)
	var schema *base.Schema
	if op != nil && op.RequestBody != nil {
		if media, found := helpers.FindMediaType(op.RequestBody.Content, request.Header.Get("Content-Type")); found && media.Schema != nil {
			schema = media.Schema.Schema()
		}
	}

	var violations []validation.Violation
	for _, failure := range failures {
		switch failure.ValidationType {
		case native.StrictValidationType:
			switch failure.ValidationSubType {
			// The pinned readOnly check runs within broad strict mode. Ordinary
			// undeclared parameters and schema-permitted properties remain valid.
			case native.StrictSubTypeProperty, native.StrictSubTypeHeader, native.StrictSubTypeQuery, native.StrictSubTypeCookie:
				continue
			case native.StrictSubTypeReadOnlyProperty:
				violations = append(violations, v.readOnlyViolation(schema, failure))
				continue
			}
		case helpers.ParameterValidation:
			violations = append(violations, v.parameterViolation(params, failure))
			continue
		case helpers.RequestBodyValidation:
			if failure.ValidationSubType == helpers.RequestBodyContentType {
				item := newViolation(validation.MediaTypeViolation, "The request media type is unsupported.")
				if op != nil && op.RequestBody != nil {
					v.locations.set(&item, op.RequestBody.GoLow().Content.KeyNode)
				}
				violations = append(violations, item)
				continue
			}
		}

		findings := v.bodyViolations(schema, failure)
		violations = append(violations, findings...)
	}
	return violations
}

func newViolation(kind validation.ViolationKind, reason string) validation.Violation {
	return validation.Violation{Kind: kind, Direction: validation.InboundDirection, Reason: reason}
}

func (v *requestValidator) parameterViolation(params []*v3.Parameter, failure *native.ValidationError) validation.Violation {
	item := newViolation(validation.ParameterViolation, "The request parameter does not satisfy the Contract.")
	switch failure.ValidationSubType {
	case helpers.ParameterValidationPath, helpers.ParameterValidationQuery, helpers.ParameterValidationHeader, helpers.ParameterValidationCookie:
		item.ParameterLocation = failure.ValidationSubType
	}
	for _, parameter := range params {
		if parameter.In == item.ParameterLocation && (parameter.Name == failure.ParameterName ||
			(parameter.In == helpers.Header && strings.EqualFold(parameter.Name, failure.ParameterName))) {
			item.ParameterName = parameter.Name
			v.locations.set(&item, parameter.GoLow().GetRootNode())
			break
		}
	}
	return item
}

func (v *requestValidator) bodyViolations(schema *base.Schema, failure *native.ValidationError) []validation.Violation {
	// The pin attaches the original error tree to every entry of the flattened report.
	for _, entry := range failure.SchemaValidationErrors {
		if native := entry.OriginalJsonSchemaError; native != nil {
			var findings []validation.Violation
			for _, unit := range helpers.FlattenSchemaOutputErrors(native.DetailedOutput()) {
				if len(unit.Errors) > 0 || unit.KeywordLocation == "" {
					continue
				}
				keyword := unit.Error.Kind.KeywordPath()
				item := newViolation(validation.BodyViolation, safeKeywordReason(keyword))
				safePath, child := safeInstanceLocation(schema, pointerSegments(unit.InstanceLocation))
				item.Pointer = bodyPointer(safePath)

				absolute := unit.AbsoluteKeywordLocation
				var location = v.locations.keyword(absolute, nil)
				if absolute == "" {
					location = v.locations.keyword(native.SchemaURL, pointerSegments(unit.KeywordLocation))
				}
				if location == nil {
					location = followNode(schemaNode(child), keyword)
				}
				if location == nil {
					location = schemaNode(child)
				}
				v.locations.set(&item, location)
				findings = append(findings, item)
			}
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
func safeInstanceLocation(schema *base.Schema, path []string) ([]string, *base.Schema) {
	for i, segment := range path {
		child := instanceChild(schema, segment, make(map[*base.Schema]bool), true)
		if child == nil {
			return path[:i], schema
		}
		schema = child.Schema()
	}
	return path, schema
}

func instanceChild(schema *base.Schema, segment string, visited map[*base.Schema]bool, allowArray bool) *base.SchemaProxy {
	if schema == nil || visited[schema] {
		return nil
	}
	visited[schema] = true
	if schema.Properties != nil {
		if property := schema.Properties.GetOrZero(segment); property != nil {
			return property
		}
	}
	if allowArray && slices.Equal(schema.Type, []string{"array"}) {
		index, err := strconv.Atoi(segment)
		if err == nil && index >= 0 && strconv.Itoa(index) == segment {
			if index < len(schema.PrefixItems) {
				return schema.PrefixItems[index]
			}
			if schema.Items != nil && schema.Items.IsA() {
				return schema.Items.A
			}
		}
	}
	for _, alternatives := range [][]*base.SchemaProxy{schema.AllOf, schema.AnyOf, schema.OneOf} {
		for _, alternative := range alternatives {
			if child := instanceChild(alternative.Schema(), segment, visited, false); child != nil {
				return child
			}
		}
	}
	return nil
}

func (v *requestValidator) readOnlyViolation(schema *base.Schema, failure *native.ValidationError) validation.Violation {
	item := newViolation(validation.BodyViolation, "The request contains a read-only property.")
	// The pin provides a typed readOnly finding but stores its instance path
	// in its message. Project only selectors confirmed by the Contract.
	prefix := "request property '" + failure.ParameterName + "' at '"
	path, ok := strings.CutPrefix(failure.Message, prefix)
	if ok {
		path, ok = strings.CutSuffix(path, "' is readOnly and should not be sent in the request")
	}
	var safePath []string
	if ok {
		safePath, schema = safeInstanceLocation(schema, directionalPath(path))
	}
	item.Pointer = bodyPointer(safePath)
	node := schemaNode(schema)
	if readOnly := followNode(node, []string{"readOnly"}); readOnly != nil {
		node = readOnly
	}
	v.locations.set(&item, node)
	return item
}

// directionalPath translates the pin's root, field and array selector notation.
func directionalPath(path string) []string {
	path, ok := strings.CutPrefix(path, "$.body")
	if !ok {
		return nil
	}
	var segments []string
	for len(path) > 0 {
		var segment string
		switch {
		case strings.HasPrefix(path, "."):
			end := strings.IndexAny(path[1:], ".[")
			if end < 0 {
				end = len(path) - 1
			}
			segment, path = path[1:1+end], path[1+end:]
		case strings.HasPrefix(path, "['"):
			segment, path, ok = strings.Cut(path[2:], "']")
		case strings.HasPrefix(path, "["):
			segment, path, ok = strings.Cut(path[1:], "]")
		default:
			return segments
		}
		if !ok {
			return segments
		}
		segments = append(segments, segment)
	}
	return segments
}
