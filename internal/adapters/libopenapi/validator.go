package libopenapi

import (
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

	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// Compile loads a Contract and retains its private validator and parser state.
func (l Loader) Compile(path string) (*contract.Contract, validation.RequestValidator, func(), error) {
	var adapter *requestValidator
	var release func()
	c, err := l.load(path, func(doc parser.Document, model *v3.Document, sources *sourceReader) {
		modelView := *model
		modelView.Servers = nil
		v := validator.NewValidatorFromV3Model(&modelView,
			options.WithFormatAssertions(), options.WithoutSecurityValidation(),
			options.WithStrictMode(), options.WithStrictRejectReadOnly())
		// The validator warms its caches from Paths. Selected-PathItem validation
		// then needs neither the router's paths nor its server prefix rules.
		modelView.Paths = nil
		adapter = &requestValidator{validator: v, model: model, locations: newSourceLocations(sources)}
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
	validator validator.Validator
	model     *v3.Document
	locations sourceLocations
}

func (v *requestValidator) ValidateRequest(match contract.RequestMatch, request *http.Request) []validation.Violation {
	path := match.Operation.Path()
	pathItem := v.model.Paths.PathItems.GetOrZero(path)
	validationRequest := request
	if len(match.PathParameters) > 0 {
		validationRequest, path = withPathCaptures(request, match.PathParameters)
	}
	_, failures := v.validator.ValidateHttpRequestSyncWithPathItem(validationRequest, pathItem, path)
	if validationRequest != request {
		request.Body = validationRequest.Body
		request.GetBody = validationRequest.GetBody
	}
	return v.requestViolations(request, pathItem, failures)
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
