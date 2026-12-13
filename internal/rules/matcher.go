package rules

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/adapters/jsonpath"
	"github.com/czen/specmoor/internal/config"
)

type predicate struct {
	config.RulePredicate
	regex      *regexp.Regexp
	expression *jsonpath.Expression
}

func compilePredicates(definitions []config.RulePredicate) ([]predicate, error) {
	normalized := slices.Clone(definitions)
	for i := range normalized {
		if normalized[i].Location == config.MatchHeader {
			normalized[i].Key = strings.ToLower(normalized[i].Key)
		}
	}
	slices.SortFunc(normalized, func(a, b config.RulePredicate) int {
		return cmp.Or(cmp.Compare(a.Location, b.Location), cmp.Compare(a.Key, b.Key),
			cmp.Compare(a.Operator, b.Operator), cmp.Compare(a.Value, b.Value))
	})
	normalized = slices.Compact(normalized)

	predicates := make([]predicate, 0, len(normalized))
	for _, definition := range normalized {
		p := predicate{RulePredicate: definition}
		if p.Location == config.MatchBody {
			var err error
			p.expression, err = jsonpath.Compile(p.Key)
			if err != nil {
				return nil, fmt.Errorf("invalid JSONPath in %s", p.DiagnosticLocation())
			}
		}
		if p.Operator == config.Regex {
			var err error
			p.regex, err = regexp.Compile(p.Value)
			if err != nil {
				return nil, fmt.Errorf("invalid regex for %s", p.DiagnosticLocation())
			}
		}
		predicates = append(predicates, p)
	}
	return predicates, nil
}

func samePredicate(a, b predicate) bool { return a.RulePredicate == b.RulePredicate }

func (r *Rule) matches(path map[string]string, request *Request) bool {
	for _, p := range r.predicates {
		var values []string
		var exists bool
		switch p.Location {
		case config.MatchPath:
			value, present := path[p.Key]
			values, exists = []string{value}, present
		case config.MatchQuery:
			values, exists = request.query[p.Key]
		case config.MatchHeader:
			values, exists = request.headers[p.Key]
		case config.MatchBody:
			body := request.decodeBody()
			if body.document == nil {
				return false
			}
			values, exists = p.expression.Lookup(body.document())
		}
		if !p.matchesValues(values, exists) {
			return false
		}
	}
	return true
}

func (p predicate) matchesValues(values []string, exists bool) bool {
	if p.Operator == config.Exists {
		return exists == (p.Value == "true")
	}
	if !exists {
		return false
	}
	for _, value := range values {
		if p.Operator == config.Exact && value == p.Value ||
			p.Operator == config.Regex && p.regex.MatchString(value) {
			return true
		}
	}
	return false
}

// Request contains the normalized request data available for Rule matching and rendering.
type Request struct {
	method     string
	path       string
	headers    map[string][]string
	query      url.Values
	decodeBody func() decodedBody
}

type decodedBody struct {
	value    any
	document func() *jsonpath.Document
}

// NewRequest builds a Rule request view from the request and its buffered body.
func NewRequest(request *http.Request, body []byte) *Request {
	headers := make(map[string][]string, len(request.Header))
	for _, key := range slices.Sorted(maps.Keys(request.Header)) {
		name := strings.ToLower(key)
		headers[name] = append(headers[name], request.Header[key]...)
	}
	if request.Host != "" {
		headers["host"] = []string{request.Host}
	}
	return &Request{
		method: request.Method, path: request.URL.Path, headers: headers, query: request.URL.Query(),
		decodeBody: sync.OnceValue(func() decodedBody { return decodeJSON(body) }),
	}
}

func decodeJSON(body []byte) decodedBody {
	if !utf8.Valid(body) || !json.Valid(body) {
		return decodedBody{}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return decodedBody{}
	}
	return decodedBody{
		value: value, document: sync.OnceValue(func() *jsonpath.Document { return jsonpath.NewDocument(value) }),
	}
}
