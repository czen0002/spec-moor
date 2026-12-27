package rules

import (
	"bytes"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"text/template"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
)

// ResponseSource identifies the configured source of a matched Rule response.
type ResponseSource string

const (
	InlineResponse   ResponseSource = "inline"
	FixtureResponse  ResponseSource = "fixture"
	TemplateResponse ResponseSource = "template"
	EmptyResponse    ResponseSource = "empty"
)

// ErrTemplateRender omits template source and request values from the error.
var ErrTemplateRender = errors.New("the Rule response template failed to render")

// ErrInlineBodyMediaType indicates that the selected wire type cannot carry a structured inline body.
var ErrInlineBodyMediaType = errors.New("an inline response other than a string requires a JSON media type")

type compiledResponse struct {
	status         int
	headers        http.Header
	source         ResponseSource
	inline         *config.InlineBody
	fixture        []byte
	fixtureMissing bool
	template       *template.Template
}

func compileResponse(source config.RuleResponse, enabled bool, fixtures *fixtureLoader) (compiledResponse, error) {
	response := compiledResponse{status: source.Status, headers: make(http.Header, len(source.Headers))}
	for name, value := range source.Headers {
		// The generator owns preference acknowledgements and net/http frames the body.
		switch name {
		case "Preference-Applied", "Transfer-Encoding", "Trailer":
			continue
		}
		response.headers.Set(name, value)
	}
	switch {
	case source.Body != nil:
		body := &config.InlineBody{JSON: bytes.Clone(source.Body.JSON)}
		if source.Body.Text != nil {
			text := *source.Body.Text
			body.Text = &text
		}
		response.source, response.inline = InlineResponse, body
	case source.Fixture != "":
		data, err := fixtures.pin(source.Fixture)
		response.fixtureMissing = !enabled && errors.Is(err, errFixtureMissing)
		if err != nil && !response.fixtureMissing {
			return compiledResponse{}, err
		}
		response.source, response.fixture = FixtureResponse, data
	case source.Template != nil:
		parsed, err := compileTemplate(*source.Template)
		if err != nil {
			return compiledResponse{}, errors.New("invalid response template")
		}
		response.source, response.template = TemplateResponse, parsed
	default:
		response.source = EmptyResponse
	}
	return response, nil
}

func (r *Rule) FixtureMissing() bool   { return r.response.fixtureMissing }
func (r *Rule) Status() int            { return r.response.status }
func (r *Rule) HasBody() bool          { return r.Source() != EmptyResponse }
func (r *Rule) Source() ResponseSource { return r.response.source }
func (r *Rule) MediaType() string      { return r.response.headers.Get("Content-Type") }

func (r *Rule) allowsBody() bool {
	return r.operation == nil || r.operation.ResponseAllowsBody(r.Status())
}

// ResponseHeaders returns the headers known before rendering the negotiated representation.
func (r *Rule) ResponseHeaders(mediaType string) http.Header {
	headers := r.response.headers.Clone()
	allowsBody := r.allowsBody()
	switch {
	case r.Status() == http.StatusResetContent:
		headers.Set("Content-Length", "0")
	case !allowsBody && contract.StatusAllowsResponseBody(r.Status()):
		// HEAD can carry the length of the corresponding GET representation.
		_, err := strconv.ParseUint(headers.Get("Content-Length"), 10, 63)
		if err != nil {
			headers.Del("Content-Length")
		}
	default:
		headers.Del("Content-Length")
	}
	if mediaType == "" || !r.HasBody() || !allowsBody {
		headers.Del("Content-Type")
	} else {
		headers.Set("Content-Type", mediaType)
	}
	return headers
}

// Render prepares independent headers and bytes for the negotiated media type.
func (r *Rule) Render(request *Request, mediaType string) (http.Header, []byte, error) {
	response := r.response
	if response.fixtureMissing {
		return nil, nil, errFixtureMissing
	}
	headers := r.ResponseHeaders(mediaType)
	if !r.allowsBody() {
		return headers, nil, nil
	}
	var body []byte
	switch response.source {
	case InlineResponse:
		parsed, _, _ := mime.ParseMediaType(mediaType)
		if parsed == "application/json" || strings.HasSuffix(parsed, "+json") {
			body = bytes.Clone(response.inline.JSON)
		} else if response.inline.Text == nil {
			return nil, nil, ErrInlineBodyMediaType
		} else {
			body = []byte(*response.inline.Text)
		}
	case FixtureResponse:
		body = bytes.Clone(response.fixture)
	case TemplateResponse:
		var output bytes.Buffer
		if err := response.template.Execute(&output, struct{ Request *Request }{request}); err != nil {
			return nil, nil, ErrTemplateRender
		}
		body = output.Bytes()
	}
	headers.Set("Content-Length", strconv.Itoa(len(body)))
	return headers, body, nil
}
