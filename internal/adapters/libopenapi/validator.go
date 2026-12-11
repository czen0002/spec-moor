package libopenapi

import (
	"bufio"
	"context"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/validation"
	parser "github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	options "github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// Compile loads a Contract and retains its private validator and parser state.
func (l Loader) Compile(path string) (*contract.Contract, validation.RequestValidator, func(), error) {
	var adapter *requestValidator
	var release func()
	c, err := l.load(path, func(doc parser.Document, model *v3.Document, sources *sourceReader) {
		modelView := *model
		modelView.Servers = nil
		// Directional checks use the decoded body to keep undeclared headers and
		// schema-permitted properties valid without using broad strict mode.
		v := validator.NewValidatorFromV3Model(&modelView,
			options.WithFormatAssertions(), options.WithoutSecurityValidation(), options.WithoutRequestBodyValidation(),
			options.WithBodyDecoder("application/json", content.DecoderFunc(recordDecodedJSON)),
			options.WithBodyDecoder("application/*+json", content.DecoderFunc(recordDecodedJSON)))
		// The validator warms its caches from Paths. Selected-PathItem validation
		// then needs neither the router's paths nor its server prefix rules.
		modelView.Paths = nil
		adapter = &requestValidator{
			validator: v, paths: validationPaths(model.Paths), locations: newSourceLocations(sources),
			branchMatchers: compileReadOnlyBranchMatchers(model.Paths, helpers.VersionToFloat(model.Version)),
		}
		release = sync.OnceFunc(func() {
			v.Release()
			releaseDocument(doc)
			*adapter = requestValidator{}
		})
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return c, adapter, release, nil
}

type requestValidator struct {
	validator      validator.Validator
	paths          map[string]*v3.PathItem
	locations      sourceLocations
	branchMatchers map[*base.Schema]func(any) bool
}

// The pinned validator appends Operation parameters to PathItem parameters.
// Preselect only the unshadowed inherited parameters for each Operation.
func validationPaths(paths *v3.Paths) map[string]*v3.PathItem {
	selected := make(map[string]*v3.PathItem)
	if paths == nil {
		return selected
	}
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
			selected[strings.ToUpper(method)+" "+path] = &view
		}
	}
	return selected
}

func (v *requestValidator) ValidateRequest(match contract.RequestMatch, request *http.Request) []validation.Violation {
	path := match.Operation.Path()
	pathItem := v.paths[request.Method+" "+path]
	validationRequest := request
	if len(match.PathParameters) > 0 {
		validationRequest, path = withPathCaptures(request, match.PathParameters)
	}
	_, failures := v.validator.ValidateHttpRequestSyncWithPathItem(validationRequest, pathItem, path)
	violations := v.requestViolations(validationRequest, pathItem, failures, requestBodyInstance{})
	violations = append(violations, v.validateBody(validationRequest, pathItem, path)...)
	if validationRequest != request {
		request.Body = validationRequest.Body
		request.GetBody = validationRequest.GetBody
	}
	return violations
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

	var data requestBodyInstance
	decodingRequest := request.WithContext(context.WithValue(request.Context(), requestBodyInstanceKey{}, &data))
	_, failures := v.validator.GetRequestBodyValidator().ValidateRequestBodyWithPathItem(decodingRequest, pathItem, path)
	request.Body, request.GetBody = decodingRequest.Body, decodingRequest.GetBody
	contentType := request.Header.Get("Content-Type")
	media, _ := helpers.FindMediaType(body.Content, contentType)
	if media != nil && media.Schema != nil && !data.decoded &&
		strings.Contains(strings.ToLower(contentType), helpers.JSONType) {
		// The pin also falls back to its JSON decoder for legacy JSON media types.
		data = replayDecodedJSON(request)
	}
	items := v.requestViolations(request, pathItem, failures, data)
	if len(items) != 0 || media == nil || media.Schema == nil {
		return items
	}
	if !data.decoded {
		// The pin can accept a declared media type without decoding its schema-backed body.
		item := newViolation(validation.MediaTypeViolation, "The request media type is unsupported.")
		v.locations.set(&item, media.GoLow().GetRootNode())
		return []validation.Violation{item}
	}
	return v.readOnlyViolations(media.Schema.Schema(), data.value)
}

type requestBodyInstanceKey struct{}

type requestBodyInstance struct {
	value   any
	decoded bool
}

func recordDecodedJSON(input *content.DecodeInput) (any, error) {
	value, err := content.JSONDecoder().Decode(input)
	if err == nil && input != nil && input.Context != nil {
		if instance, ok := input.Context.Value(requestBodyInstanceKey{}).(*requestBodyInstance); ok {
			instance.value, instance.decoded = value, true
		}
	}
	return value, err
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

// The pinned path parameter validator reads captures from EscapedPath. Give it
// each canonically selected capture in its own segment to preserve boundaries.
func withPathCaptures(request *http.Request, captures map[string]string) (*http.Request, string) {
	var path, escaped, template strings.Builder
	for _, name := range slices.Sorted(maps.Keys(captures)) {
		value := captures[name]
		path.WriteByte('/')
		path.WriteString(value)
		escaped.WriteByte('/')
		escaped.WriteString(url.PathEscape(value))
		template.WriteString("/{")
		template.WriteString(name)
		template.WriteByte('}')
	}
	target := *request.URL
	target.Path, target.RawPath, target.Fragment, target.RawFragment = path.String(), escaped.String(), "", ""
	copy := *request
	copy.URL = &target
	return &copy, template.String()
}
