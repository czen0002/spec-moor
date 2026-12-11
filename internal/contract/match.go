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

	escapedPathParameters map[string]string
}

// EscapedPathParameter returns the original span so validation can distinguish
// serialization delimiters from percent-encoded parameter data.
func (m RequestMatch) EscapedPathParameter(name string) (string, bool) {
	value, found := m.escapedPathParameters[name]
	return value, found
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
	escapedSegments := strings.Split(escapedPath, "/")
	segments := make([]string, len(escapedSegments))
	for i, segment := range escapedSegments {
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return RequestMatch{}
		}
		segments[i] = decoded
	}
	for _, path := range c.paths {
		match, matched := path.match(segments, escapedSegments)
		if !matched {
			continue
		}
		if op, exists := c.byMethodPath[method+" "+path.template]; exists {
			match.PathMatched, match.Operation = true, &op
			return match
		}
		return RequestMatch{PathMatched: true, Allow: slices.Clone(path.methods)}
	}
	return RequestMatch{}
}

func (p operationPath) match(segments, escapedSegments []string) (RequestMatch, bool) {
	if len(segments) != len(p.segments) {
		return RequestMatch{}, false
	}
	var match RequestMatch
	for i, segment := range p.segments {
		decoded, escaped := segments[i], escapedSegments[i]
		if segment.expression == nil {
			if segment.literal != decoded {
				return RequestMatch{}, false
			}
			continue
		}
		captures := segment.expression.FindStringSubmatchIndex(decoded)
		if captures == nil {
			return RequestMatch{}, false
		}
		if match.PathParameters == nil {
			match.PathParameters = make(map[string]string)
			match.escapedPathParameters = make(map[string]string)
		}
		decodedOffset, escapedOffset := 0, 0
		for i, name := range segment.parameters {
			start, end := captures[2*i+2], captures[2*i+3]
			escapedStart := advanceEscaped(escaped, escapedOffset, start-decodedOffset)
			escapedEnd := advanceEscaped(escaped, escapedStart, end-start)
			match.PathParameters[name] = decoded[start:end]
			match.escapedPathParameters[name] = escaped[escapedStart:escapedEnd]
			decodedOffset, escapedOffset = end, escapedEnd
		}
	}
	return match, true
}

// Each valid escape represents one decoded byte, including within UTF-8 text.
func advanceEscaped(segment string, offset, count int) int {
	for range count {
		if segment[offset] == '%' {
			offset += 3
		} else {
			offset++
		}
	}
	return offset
}
