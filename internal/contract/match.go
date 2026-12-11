package contract

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// RequestMatch carries the selected path, any Operation and its decoded parameters.
// A matched path with no Operation does not support the request method.
type RequestMatch struct {
	PathMatched    bool
	Operation      *Operation
	PathParameters map[string]string `json:"-"`
	Allow          []string
}

type operationPath struct {
	template string
	segments []pathSegment
	methods  []string
}

type pathSegment struct {
	literal    string
	expression *regexp.Regexp
	parameters []string
}

var pathParameter = regexp.MustCompile(`\{([^{}]+)\}`)

func newOperationPath(template string, methods []string) operationPath {
	path := operationPath{template: template, methods: methods}
	slices.Sort(path.methods)
	for _, value := range strings.Split(template, "/") {
		segment := pathSegment{literal: decodeLiteral(value)}
		var expression strings.Builder
		last := 0
		for _, offsets := range pathParameter.FindAllStringSubmatchIndex(value, -1) {
			expression.WriteString(regexp.QuoteMeta(decodeLiteral(value[last:offsets[0]])))
			expression.WriteString("((?s:.+?))")
			segment.parameters = append(segment.parameters, value[offsets[2]:offsets[3]])
			last = offsets[1]
		}
		if len(segment.parameters) > 0 {
			expression.WriteString(regexp.QuoteMeta(decodeLiteral(value[last:])))
			segment.expression = regexp.MustCompile("^" + expression.String() + "$")
		}
		path.segments = append(path.segments, segment)
	}
	return path
}

func decodeLiteral(value string) string {
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}

func compareOperationPaths(a, b operationPath) int {
	for i := range min(len(a.segments), len(b.segments)) {
		at, bt := a.segments[i].expression != nil, b.segments[i].expression != nil
		if at != bt {
			if at {
				return 1
			}
			return -1
		}
	}
	return cmp.Compare(len(a.segments), len(b.segments))
}

// MatchRequest selects the path before checking its methods.
func (c *Contract) MatchRequest(method, escapedPath string) RequestMatch {
	if escapedPath == "" {
		escapedPath = "/"
	}
	segments := strings.Split(escapedPath, "/")
	for i, segment := range segments {
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return RequestMatch{}
		}
		segments[i] = decoded
	}
	for _, path := range c.paths {
		parameters, matched := path.match(segments)
		if !matched {
			continue
		}
		if op, exists := c.byMethodPath[method+" "+path.template]; exists {
			return RequestMatch{PathMatched: true, Operation: &op, PathParameters: parameters}
		}
		return RequestMatch{PathMatched: true, Allow: slices.Clone(path.methods)}
	}
	return RequestMatch{}
}

func (p operationPath) match(segments []string) (map[string]string, bool) {
	if len(segments) != len(p.segments) {
		return nil, false
	}
	var parameters map[string]string
	for i, segment := range p.segments {
		if segment.expression == nil {
			if segment.literal != segments[i] {
				return nil, false
			}
			continue
		}
		captures := segment.expression.FindStringSubmatch(segments[i])
		if captures == nil {
			return nil, false
		}
		if parameters == nil {
			parameters = make(map[string]string)
		}
		for i, name := range segment.parameters {
			parameters[name] = captures[i+1]
		}
	}
	return parameters, true
}
