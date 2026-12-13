package libopenapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type responseHeader struct {
	name      string
	key       string
	model     *v3.Header
	mediaType string
	media     *v3.MediaType
	schema    responseSchema
	wire      compiledParameterSchema
}

func compileResponseHeader(name string, header *v3.Header, compile func(*base.SchemaProxy) responseSchema) responseHeader {
	entry := responseHeader{name: name, key: http.CanonicalHeaderKey(name), model: header}
	if media := header.Content.First(); media != nil && header.Schema == nil {
		entry.mediaType, entry.media = media.Key(), media.Value()
		entry.schema = compile(entry.media.Schema)
		return entry
	}
	entry.schema = compile(header.Schema)
	compiled := entry.schema.compiled
	if compiled != nil {
		kinds := pathParameterKinds(compiled)
		if !slices.Contains(kinds, helpers.String) {
			kinds = append(kinds, helpers.String)
		}
		entry.wire = compiledParameterSchema{validate: compiled.Validate, kinds: kinds, collection: compiled}
	}
	return entry
}

func (v *requestValidator) checkResponseHeader(header responseHeader, values []string) ([]validation.Violation, error) {
	item := responseViolation(validation.ParameterViolation, "The response header does not satisfy the Contract.")
	item.ParameterName, item.ParameterLocation = header.name, "header"
	location := header.model.GoLow().GetRootNode()
	v.locations.set(&item, location)
	if len(values) == 0 {
		if header.model.Required {
			item.Reason = "A required response header is missing."
			v.locations.set(&item, header.model.GoLow().Required.KeyNode)
			return []validation.Violation{item}, nil
		}
		return nil, nil
	}
	if header.schema.declared && header.schema.compiled == nil {
		return nil, errors.New("the response header schema could not be compiled")
	}
	if schemaLocation := schemaNode(header.schema.model); v.locations.origins[schemaLocation] != item.SpecFile {
		v.locations.set(&item, schemaLocation)
	}
	base := item
	var writeOnly validation.Violation
	raw := strings.Join(values, ",")
	setSchemaLocation := func(value any, err error) {
		node := v.locations.parameterSchemaFailure(header.schema.model, requestBodyInstance{value: value, decoded: true}, err, header.media == nil, "")
		v.locations.set(&item, node)
	}
	direction := func(value any) bool {
		findings := v.writeOnlyFindings(header.schema.model, value)
		if len(findings) == 0 {
			return true
		}
		if writeOnly.Kind == "" {
			writeOnly = base
			writeOnly.Reason = writeOnlyReason
			v.locations.set(&writeOnly, writeOnlyNode(findings[0].schema))
		}
		return false
	}
	if header.media != nil {
		value, err := v.decodeResponseContent(header.media, header.schema.model, header.mediaType, nil, []byte(raw))
		if err != nil {
			return []validation.Violation{item}, nil
		}
		if header.schema.compiled == nil {
			return nil, nil
		}
		var findings []validation.Violation
		value, err = header.schema.validateValue(value, header.mediaType)
		if err != nil {
			setSchemaLocation(value, err)
			findings = append(findings, item)
		}
		if !direction(value) {
			findings = append(findings, writeOnly)
		}
		return findings, nil
	}
	var schemaAccepted bool
	checks := parameterChecks{
		collectionCandidate: func(value any) bool {
			schemaAccepted = true
			return direction(value)
		},
		collectionFailure: func(value any, err error) {
			setSchemaLocation(value, err)
			direction(value)
		},
	}
	if header.schema.compiled == nil || header.acceptsWireValue(raw, checks) {
		return nil, nil
	}
	var findings []validation.Violation
	if !schemaAccepted {
		findings = append(findings, item)
	}
	if writeOnly.Kind != "" {
		findings = append(findings, writeOnly)
	}
	return findings, nil
}

func (h responseHeader) acceptsWireValue(raw string, checks parameterChecks) bool {
	ctx := context.Background()
	for _, kind := range h.wire.kinds {
		switch kind {
		case helpers.Array:
			parts := strings.Split(raw, ",")
			tokens := make([]pathCollectionToken, len(parts))
			for i, part := range parts {
				tokens[i].value = strings.TrimSpace(part)
			}
			if h.wire.acceptsCollection(ctx, kind, tokens, checks) {
				return true
			}
		case helpers.Object:
			tokens, ok := objectTokens(strings.Split(raw, ","), h.model.Explode, false, strings.TrimSpace)
			if ok && h.wire.acceptsCollection(ctx, kind, tokens, checks) {
				return true
			}
		default:
			if candidate, ok := pathScalar(raw, kind); ok {
				err := h.wire.validate(candidate.value)
				if err == nil {
					return true
				}
				checks.collectionFailure(candidate.value, err)
			}
		}
	}
	return false
}
