package libopenapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/validation"
	"github.com/pb33f/jsonschema/v6"
	parser "github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi-validator/helpers"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// CompiledContract exposes validation and rendering without the private parser state.
type CompiledContract interface {
	validation.Validator
	generator.SchemaRenderer
	generator.ResponseExamples
}

// Compile loads a Contract and retains its private validator and parser state.
func (l Loader) Compile(path string) (*contract.Contract, CompiledContract, func(), error) {
	return l.CompileInputs(path, nil)
}

func (l Loader) CompileInputs(path string, capture *inputs.Capture) (*contract.Contract, CompiledContract, func(), error) {
	read := func(path string) ([]byte, fs.FileInfo, error) {
		data, info, err := readSource(path)
		capture.Record(inputs.Path{Name: path}, data, err, func() ([]byte, error) {
			data, _, err := readSource(path)
			return data, err
		})
		return data, info, err
	}
	var adapter *requestValidator
	var release func()
	c, err := l.load(path, read, func(doc parser.Document, model *v3.Document, sources *sourceReader) {
		modelView := *model
		modelView.Servers = nil
		// Directional checks use the decoded body to keep undeclared headers and
		// schema-permitted properties valid without using broad strict mode.
		validatorOptions := []options.Option{
			options.WithFormatAssertions(), options.WithoutSecurityValidation(), options.WithoutRequestBodyValidation(),
		}
		for _, registration := range content.StandardDecoderRegistrations() {
			validatorOptions = append(validatorOptions, options.WithBodyDecoder(registration.MediaType, recordDecoded(registration)))
		}
		v := validator.NewValidatorFromV3Model(&modelView, validatorOptions...)
		// The validator warms its caches from Paths. Selected-PathItem validation
		// then needs neither the router's paths nor its server prefix rules.
		modelView.Paths = nil
		version := helpers.VersionToFloat(model.Version)
		adapter = &requestValidator{
			validator:        v,
			paths:            compileValidationPaths(model.Paths, version),
			locations:        newSourceLocations(sources),
			requestSchemas:   compileDirectionalSchemas(model.Paths, version, requestDirection),
			pathParameters:   compilePathParameters(model.Paths, version),
			responses:        compileValidationResponses(model.Paths, version),
			responseDecoders: content.NewRegistry(content.StandardDecoderRegistrations(), nil),
			responseSchemas:  compileDirectionalSchemas(model.Paths, version, responseDirection),
		}
		adapter.renderSchemas = adapter.buildRenderSchemas()
		adapter.renderFormats = adapter.responseFormats()
		release = sync.OnceFunc(func() {
			v.Release()
			releaseDocument(doc)
			*adapter = requestValidator{}
		})
	})
	if err != nil {
		return nil, nil, nil, err
	}
	adapter.contract = c
	return c, adapter, release, nil
}

type requestValidator struct {
	contract         *contract.Contract
	responses        map[string]operationResponses
	responseDecoders *content.Registry
	responseSchemas  directionalSchemas
	renderSchemas    map[renderRoot]renderView
	renderFormats    map[string]*jsonschema.Format
	validator        validator.Validator
	paths            map[string]validationPath
	locations        sourceLocations
	requestSchemas   directionalSchemas
	pathParameters   map[*v3.Parameter]compiledPathParameter
}

type validationPath struct {
	item  *v3.PathItem
	named namedParameterValidation
}

// The pinned validator appends Operation parameters to PathItem parameters.
// Preselect only the unshadowed inherited parameters for each Operation.
func compileValidationPaths(paths *v3.Paths, version float32) map[string]validationPath {
	selected := make(map[string]validationPath)
	if paths == nil {
		return selected
	}
	opts := options.NewValidationOptions(options.WithFormatAssertions())
	defer opts.Release()
	decoders := content.NewRegistry(content.StandardDecoderRegistrations(), nil)
	for path, item := range paths.PathItems.FromOldest() {
		for method, op := range item.GetOperations().FromOldest() {
			view := *item
			inherited := make([]*v3.Parameter, 0, len(item.Parameters))
			for _, parameter := range item.Parameters {
				if !slices.ContainsFunc(op.Parameters, func(override *v3.Parameter) bool {
					return parameter.In == override.In && parameter.Name == override.Name
				}) {
					inherited = append(inherited, parameter)
				}
			}
			// The validator may append during concurrent requests.
			view.Parameters = slices.Clip(inherited)
			named := compileNamedParameters(slices.Concat(inherited, op.Parameters), decoders, opts, version)
			if named.pathItem == nil {
				named.pathItem = &view
			}
			selected[strings.ToUpper(method)+" "+path] = validationPath{item: &view, named: named}
		}
	}
	return selected
}

func (v *requestValidator) ValidateRequest(match contract.RequestMatch, request *http.Request) []validation.Violation {
	path := match.Operation.Path()
	selected := v.paths[request.Method+" "+path]
	pathItem := selected.item
	params := helpers.ExtractParamsForOperation(request, pathItem)
	violations := v.validatePathParameters(request.Context(), match, params)
	if request.Context().Err() != nil {
		return nil
	}
	parameters := v.validator.GetParameterValidator()
	_, cookies := parameters.ValidateCookieParamsWithPathItem(request, selected.named.pathItem, path)
	_, headers := parameters.ValidateHeaderParamsWithPathItem(request, selected.named.pathItem, path)
	queryValues := selected.named.queryValues(request)
	_, query := parameters.ValidateQueryParamsWithPathItem(request, selected.named.queryWirePathItem(queryValues), path)
	// The pin can report object header and cookie errors as query errors.
	violations = v.appendParameterViolations(violations, params, helpers.Cookie, cookies)
	violations = v.appendParameterViolations(violations, params, helpers.Header, headers)
	violations = v.appendParameterViolations(violations, params, helpers.Query, query)
	for _, location := range []string{helpers.Cookie, helpers.Header, helpers.Query} {
		violations = v.appendNamedParameterViolations(violations, request, selected.named, location, queryValues)
	}
	return append(violations, v.validateBody(request, pathItem, path)...)
}

func (v *requestValidator) validateBody(request *http.Request, pathItem *v3.PathItem, path string) []validation.Violation {
	body := helpers.ExtractOperation(request, pathItem).RequestBody
	if body == nil {
		return nil
	}

	present, err := peekRequestBody(request)
	if err != nil || !present && body.Required != nil && *body.Required {
		item := newViolation(validation.BodyViolation, "The request body is required.")
		node := body.GoLow().Required.KeyNode
		if err != nil {
			item.Reason = "The request body could not be read."
			node = body.GoLow().Content.KeyNode
		}
		item.Pointer = bodyPointer(nil)
		v.locations.set(&item, node)
		return []validation.Violation{item}
	}
	if !present {
		return nil
	}
	if strings.TrimSpace(request.Header.Get("Content-Type")) == "" {
		item := newViolation(validation.MediaTypeViolation, "The request media type is unsupported.")
		v.locations.set(&item, body.GoLow().Content.KeyNode)
		return []validation.Violation{item}
	}

	contentType := request.Header.Get("Content-Type")
	media, _ := helpers.FindMediaType(body.Content, contentType)
	mediaType, _ := content.NormalizeMediaType(contentType)
	// Include the legacy forms handled by recordDecoded and replayDecodedJSON.
	jsonBody := isJSONMediaType(mediaType) || mediaType == "text/json" || mediaType == "text/x-json" || mediaType == "application/x-json"
	if media != nil && jsonBody {
		// A schema may be absent. Even when present, decoding can replace
		// invalid UTF-8 or accept whitespace. Check the wire bytes first.
		const limit = 10 << 20
		raw, err := io.ReadAll(io.LimitReader(request.Body, limit+1))
		request.Body = bufferedBody{Reader: bytes.NewReader(raw), Closer: request.Body}
		if err != nil || len(raw) > limit || !utf8.Valid(raw) || !json.Valid(raw) {
			item := newViolation(validation.BodyViolation, "The request body must be a single UTF-8 JSON value.")
			item.Pointer = bodyPointer(nil)
			v.locations.set(&item, media.GoLow().GetRootNode())
			return []validation.Violation{item}
		}
	}

	var data requestBodyInstance
	decodingRequest := request.WithContext(context.WithValue(request.Context(), requestBodyInstanceKey{}, &data))
	_, failures := v.validator.GetRequestBodyValidator().ValidateRequestBodyWithPathItem(decodingRequest, pathItem, path)
	request.Body, request.GetBody = decodingRequest.Body, decodingRequest.GetBody
	if media != nil && media.Schema != nil && !data.decoded &&
		strings.Contains(strings.ToLower(contentType), helpers.JSONType) {
		// The pin also falls back to its JSON decoder for legacy JSON media types.
		data = replayDecodedJSON(request)
	}
	items := v.requestBodyViolations(body, media, failures, data)
	if media == nil || media.Schema == nil {
		return items
	}
	if data.decoded {
		return append(items, v.readOnlyViolations(media.Schema.Schema(), data.value)...)
	}
	if len(items) != 0 {
		return items
	}
	// The pin can accept a declared media type without decoding its schema-backed body.
	item := newViolation(validation.MediaTypeViolation, "The request media type is unsupported.")
	v.locations.set(&item, media.GoLow().GetRootNode())
	return []validation.Violation{item}
}

type requestBodyInstanceKey struct{}

type requestBodyInstance struct {
	value   any
	decoded bool
}

func recordDecoded(registration content.Registration) content.Decoder {
	return content.DecoderFunc(func(input *content.DecodeInput) (any, error) {
		decoder := registration.Decoder
		// Keep legacy JSON dispatch when the text wildcard would intercept it.
		if registration.MediaType == "text/*" && strings.Contains(input.MediaType, helpers.JSONType) {
			decoder = content.JSONDecoder()
		}
		value, err := decoder.Decode(input)
		if err == nil && input != nil && input.Context != nil {
			if instance, ok := input.Context.Value(requestBodyInstanceKey{}).(*requestBodyInstance); ok {
				instance.value, instance.decoded = value, true
			}
		}
		return value, err
	})
}

func replayDecodedJSON(request *http.Request) requestBodyInstance {
	if request.GetBody == nil {
		return requestBodyInstance{}
	}
	body, err := request.GetBody()
	if err != nil || body == nil {
		return requestBodyInstance{}
	}
	defer body.Close()
	value, err := content.JSONDecoder().Decode(&content.DecodeInput{Body: body})
	return requestBodyInstance{value: value, decoded: err == nil}
}

type bufferedBody struct {
	io.Reader
	io.Closer
}

func peekRequestBody(request *http.Request) (bool, error) {
	if request.Body == nil || request.Body == http.NoBody {
		return false, nil
	}
	reader := bufio.NewReaderSize(request.Body, 1)
	request.Body = bufferedBody{Reader: reader, Closer: request.Body}
	_, err := reader.Peek(1)
	if err == io.EOF {
		return false, nil
	}
	return err == nil, err
}
