package libopenapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/jsonschema/v6"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type operationResponses struct {
	location     *yaml.Node
	declarations map[string]compiledResponse
}

type compiledResponse struct {
	model   *v3.Response
	media   map[string]responseSchema
	headers []responseHeader
}

type responseSchema struct {
	model    *base.Schema
	compiled *jsonschema.Schema
	declared bool
}

// Compile response contexts before serving so validation never changes the
// document or compiles schemas on the request path.
func compileValidationResponses(paths *v3.Paths, version float32) map[string]operationResponses {
	result := make(map[string]operationResponses)
	if paths == nil {
		return result
	}
	opts := options.NewValidationOptions(options.WithFormatAssertions())
	defer opts.Release()
	schemas := make(map[*base.Schema]responseSchema)
	compile := func(proxy *base.SchemaProxy) responseSchema {
		if proxy == nil {
			return responseSchema{}
		}
		model := proxy.Schema()
		if found, ok := schemas[model]; ok {
			return found
		}
		schema := responseSchema{model: model, declared: true, compiled: compileResponseSchema(model, opts, version)}
		schemas[model] = schema
		return schema
	}
	for path, pathItem := range paths.PathItems.FromOldest() {
		for method, op := range pathItem.GetOperations().FromOldest() {
			entry := operationResponses{location: op.GoLow().GetRootNode(), declarations: make(map[string]compiledResponse)}
			if op.Responses != nil {
				entry.location = op.Responses.GoLow().GetRootNode()
			}
			for key, response := range responseEntries(op.Responses) {
				compiled := compiledResponse{model: response, media: make(map[string]responseSchema)}
				for mediaType, media := range response.Content.FromOldest() {
					compiled.media[mediaType] = compile(media.Schema)
				}
				for name, header := range response.Headers.FromOldest() {
					// OpenAPI uses the content map for Content-Type.
					if !strings.EqualFold(name, "Content-Type") {
						compiled.headers = append(compiled.headers, compileResponseHeader(name, header, compile))
					}
				}
				entry.declarations[key] = compiled
			}
			result[strings.ToUpper(method)+" "+path] = entry
		}
	}
	return result
}

func (v *requestValidator) operationResponses(op *contract.Operation) (operationResponses, error) {
	if op == nil || v.contract == nil {
		return operationResponses{}, errors.New("response validation requires a compiled Operation")
	}
	operation, found := v.contract.OperationByMethodPath(op.Method(), op.Path())
	if !found || operation != *op {
		return operationResponses{}, errors.New("the Operation does not belong to this compiled Contract")
	}
	return v.responses[operation.Method()+" "+operation.Path()], nil
}

func (v *requestValidator) ValidateResponse(op *contract.Operation, status int, headers http.Header, body []byte) ([]validation.Violation, error) {
	return v.validateResponse(op, status, headers, &body, false)
}

func (v *requestValidator) ValidateResponseMetadata(op *contract.Operation, status int, headers http.Header, deferContentLength bool) ([]validation.Violation, error) {
	return v.validateResponse(op, status, headers, nil, deferContentLength)
}

// A nil body pointer means the payload is unavailable during Reconciliation.
func (v *requestValidator) validateResponse(op *contract.Operation, status int, headers http.Header, body *[]byte, deferContentLength bool) ([]validation.Violation, error) {
	responses, err := v.operationResponses(op)
	if err != nil {
		return nil, err
	}
	declaration := op.ResponseDeclaration(status)
	response, found := responses.declarations[declaration.Key]
	if !found {
		item := responseViolation(validation.StatusViolation, "The response status is undeclared for the Operation.")
		v.locations.set(&item, responses.location)
		return []validation.Violation{item}, nil
	}

	canonical := make(http.Header, len(headers))
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		key := http.CanonicalHeaderKey(name)
		canonical[key] = append(canonical[key], headers[name]...)
	}
	var findings []validation.Violation
	for _, header := range response.headers {
		values := canonical[header.key]
		if deferContentLength && header.key == "Content-Length" && len(values) != 0 {
			continue
		}
		headerFindings, err := v.checkResponseHeader(header, values)
		if err != nil {
			return nil, err
		}
		findings = append(findings, headerFindings...)
	}
	bodyFindings, err := v.checkResponseContent(op, status, declaration.MediaTypes, response, canonical, body)
	return append(findings, bodyFindings...), err
}

func (v *requestValidator) checkResponseContent(op *contract.Operation, status int, declarations []string, response compiledResponse, headers http.Header, body *[]byte) ([]validation.Violation, error) {
	contentType := headers.Values("Content-Type")
	location := response.model.GoLow().GetRootNode()
	if !op.ResponseAllowsBody(status) || len(response.media) == 0 {
		var findings []validation.Violation
		if body != nil && len(*body) != 0 {
			findings = append(findings, v.responseBodyViolation("The response must omit its body.", location))
		}
		if len(contentType) != 0 {
			item := responseViolation(validation.MediaTypeViolation, "The response must omit Content-Type.")
			v.locations.set(&item, location)
			findings = append(findings, item)
		}
		return findings, nil
	}

	if len(contentType) == 1 {
		key := validation.FindResponseMediaType(declarations, contentType[0])
		if key != "" {
			if body == nil {
				return nil, nil
			}
			return v.checkResponseMedia(response.model.Content.GetOrZero(key), response.media[key], contentType[0], headers, *body)
		}
	}
	item := responseViolation(validation.MediaTypeViolation, "The response media type is unsupported for the selected status.")
	v.locations.set(&item, location)
	v.locations.set(&item, response.model.GoLow().Content.KeyNode)
	return []validation.Violation{item}, nil
}

func (v *requestValidator) checkResponseMedia(media *v3.MediaType, schema responseSchema, contentType string, headers http.Header, body []byte) ([]validation.Violation, error) {
	if !schema.declared {
		mediaType, _ := content.NormalizeMediaType(contentType)
		invalidJSON := isResponseJSON(mediaType) && (!utf8.Valid(body) || !json.Valid(body))
		invalidXML := isResponseXML(mediaType) && !readResponseXML(body, nil)
		if invalidJSON || invalidXML {
			return []validation.Violation{v.responseBodyViolation("The response body could not be decoded.", media.GoLow().GetRootNode())}, nil
		}
		return nil, nil
	}
	if schema.compiled == nil {
		return nil, errors.New("the response body schema could not be compiled")
	}
	location := schemaNode(schema.model)
	value, err := v.decodeResponseContent(media, schema.model, contentType, headers, body)
	if err != nil {
		return []validation.Violation{v.responseBodyViolation("The response body could not be decoded.", location)}, nil
	}
	var findings []validation.Violation
	value, err = schema.validateValue(value, contentType)
	if err != nil {
		findings = v.schemaBodyViolations(schema.model, err, requestBodyInstance{value: value, decoded: true}, validation.OutboundDirection)
		if len(findings) == 0 {
			findings = append(findings, v.responseBodyViolation("The response body does not satisfy the Contract.", location))
		}
	}
	for _, finding := range v.writeOnlyFindings(schema.model, value) {
		item := responseViolation(validation.BodyViolation, writeOnlyReason)
		item.Pointer = &finding.pointer
		v.locations.set(&item, writeOnlyNode(finding.schema))
		findings = append(findings, item)
	}
	return findings, nil
}

// text/plain also carries scalar numbers and booleans. Keep the literal
// string when it already satisfies the schema.
func (schema responseSchema) validateValue(value any, contentType string) (any, error) {
	err := schema.compiled.Validate(value)
	if err == nil {
		return value, nil
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType != "text/plain" {
		return value, err
	}
	raw, ok := value.(string)
	if !ok {
		return value, err
	}
	var interpreted bool
	for _, kind := range pathParameterKinds(schema.compiled) {
		if kind == helpers.String {
			continue
		}
		candidate, ok := pathScalar(raw, kind)
		if !ok {
			continue
		}
		failure := schema.compiled.Validate(candidate.value)
		if failure == nil {
			return candidate.value, nil
		}
		if !interpreted {
			value, err, interpreted = candidate.value, failure, true
		}
	}
	return value, err
}

func (v *requestValidator) decodeResponseContent(media *v3.MediaType, schema *base.Schema, contentType string, headers http.Header, body []byte) (any, error) {
	decoder, mediaType, parameters := v.responseDecoders.Decoder(contentType)
	if isResponseJSON(mediaType) {
		if !utf8.Valid(body) {
			return nil, errors.New("invalid UTF-8 in JSON response")
		}
		// Preserve the distinction between empty bytes, JSON null and large integers.
		data := json.NewDecoder(bytes.NewReader(body))
		data.UseNumber()
		var value any
		if err := data.Decode(&value); err != nil {
			return nil, err
		}
		if _, err := data.Token(); !errors.Is(err, io.EOF) {
			return nil, errors.New("invalid JSON response")
		}
		return value, nil
	}
	if isResponseXML(mediaType) {
		var root responseXMLElement
		if !readResponseXML(body, &root) {
			return nil, errors.New("invalid XML response")
		}
		return root.value(schema), nil
	}
	if decoder == nil {
		// An opaque representation carries the Rule or Fixture bytes directly.
		// Validate them as a string against the declared schema.
		return string(body), nil
	}
	return decoder.Decode(&content.DecodeInput{
		Body: bytes.NewReader(body), Header: headers, MediaType: mediaType, Parameters: parameters,
		Schema: schema, Encoding: media.Encoding, Direction: content.Response,
	})
}

func isResponseJSON(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func isResponseXML(mediaType string) bool {
	return mediaType == "application/xml" || mediaType == "text/xml"
}

func (v *requestValidator) responseBodyViolation(reason string, location *yaml.Node) validation.Violation {
	item := responseViolation(validation.BodyViolation, reason)
	item.Pointer = bodyPointer(nil)
	v.locations.set(&item, location)
	return item
}

func responseViolation(kind validation.ViolationKind, reason string) validation.Violation {
	return validation.Violation{Direction: validation.OutboundDirection, Kind: kind, Reason: reason}
}

const writeOnlyReason = "The response contains a write-only property."

func (v *requestValidator) writeOnlyFindings(schema *base.Schema, value any) []directionalFinding {
	return findDirectionalProperties(v.responseSchemas, responseDirection, schema, value)
}

func writeOnlyNode(schema *base.Schema) *yaml.Node {
	return followNode(schemaNode(schema), []string{"writeOnly"})
}
