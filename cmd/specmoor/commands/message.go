package commands

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/czen/specmoor/internal/application"
	"github.com/spf13/cobra"
)

const maxMessageBody = 10 * 1024 * 1024

type messageFlags struct {
	headers, query, bodies []string
	request                bool
}

func (flags *messageFlags) register(cmd *cobra.Command, request bool) {
	flags.request = request
	f := cmd.Flags()
	f.StringArrayVar(&flags.headers, "header", nil, "HTTP header in the form 'Name: value' (repeatable)")
	f.StringArrayVar(&flags.bodies, "body", nil, "HTTP body as literal text, @file, or - for stdin")
	if request {
		f.StringArrayVar(&flags.query, "query", nil, "HTTP query parameter in the form key=value (repeatable)")
	}
	// Flag parser errors can include raw values from the command line.
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return errors.New("invalid command flags (see --help)")
	})
}

func (flags *messageFlags) readRequest(method, path string, stdin io.Reader) (application.Message, error) {
	if !isHTTPToken(method) {
		return application.Message{}, errors.New("invalid HTTP method")
	}
	target, err := url.ParseRequestURI(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || target.EscapedPath() != path {
		return application.Message{}, errors.New("request path must be a concrete escaped path beginning with / (use --query for query parameters)")
	}
	msg, err := flags.read(stdin)
	if err != nil {
		return application.Message{}, err
	}
	msg.Method, msg.Path = method, path
	return msg, nil
}

func (flags *messageFlags) read(stdin io.Reader) (application.Message, error) {
	if len(flags.bodies) > 1 {
		return application.Message{}, errors.New("--body may only be specified once")
	}
	msg := application.Message{Header: make(http.Header), Query: make(url.Values)}
	for _, raw := range flags.headers {
		name, value, found := strings.Cut(raw, ":")
		if !found || !isHTTPToken(name) || strings.ContainsFunc(value, func(r rune) bool {
			return r < ' ' && r != '\t' || r == '\x7f'
		}) {
			return application.Message{}, errors.New("invalid --header (expected 'Name: value')")
		}
		msg.Header.Add(name, strings.Trim(value, " \t"))
	}
	if values := msg.Header.Values("Content-Type"); flags.request && len(values) > 0 {
		if len(values) > 1 {
			return application.Message{}, errors.New("Content-Type may only be specified once")
		}
		mediaType, _, err := mime.ParseMediaType(values[0])
		if err != nil || !strings.Contains(mediaType, "/") || strings.Contains(mediaType, "*") {
			return application.Message{}, errors.New("invalid Content-Type header")
		}
	}
	for _, raw := range flags.query {
		key, value, found := strings.Cut(raw, "=")
		if !found || key == "" {
			return application.Message{}, errors.New("invalid --query (expected key=value)")
		}
		msg.Query.Add(key, value)
	}
	if len(flags.bodies) == 1 {
		body, err := readMessageBody(flags.bodies[0], stdin)
		if err != nil {
			return application.Message{}, err
		}
		msg.Body = body
	}
	return msg, nil
}

func isHTTPToken(value string) bool {
	return value != "" && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("!#$%&'*+-.^_`|~", r))
	})
}

func readMessageBody(source string, stdin io.Reader) ([]byte, error) {
	var input io.Reader
	switch {
	case source == "-":
		input = stdin
	case strings.HasPrefix(source, "@"):
		file, err := os.Open(source[1:])
		if err != nil {
			return nil, errors.New("could not open --body file")
		}
		defer file.Close()
		input = file
	default:
		input = strings.NewReader(source)
	}
	body, err := io.ReadAll(io.LimitReader(input, maxMessageBody+1))
	if err != nil {
		return nil, errors.New("could not read --body")
	}
	if len(body) > maxMessageBody {
		return nil, errors.New("--body exceeds 10 MiB")
	}
	return body, nil
}
