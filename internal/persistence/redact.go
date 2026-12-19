package persistence

import (
	"bytes"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/contract"
)

const redacted = "[REDACTED]"

type credentialFields struct {
	Headers []string `json:"headers,omitempty"`
	Query   []string `json:"query,omitempty"`
}

// ClassifyCredentials keeps the names recognized by the Snapshot that served the request.
func (entry *Entry) ClassifyCredentials(c *contract.Contract) {
	fields := &credentialFields{}
	for _, headers := range []http.Header{entry.RequestHeaders, entry.ResponseHeaders} {
		for name := range headers {
			if canonical := http.CanonicalHeaderKey(name); c.IsCredentialField("header", name) &&
				!slices.Contains(fields.Headers, canonical) {
				fields.Headers = append(fields.Headers, canonical)
			}
		}
	}
	for field := range strings.SplitSeq(entry.Query, "&") {
		if _, decoded, err := queryFieldKey(field); err == nil && c.IsCredentialField("query", decoded) &&
			!slices.Contains(fields.Query, decoded) {
			fields.Query = append(fields.Query, decoded)
		}
	}
	entry.credentials = fields
}

// MaskCredentials uses the original and current classifications, suppressing unclassified
// metadata if either is unavailable.
func (entry *Entry) MaskCredentials(c *contract.Contract) {
	fields := entry.credentials
	entry.maskHeaders(entry.RequestHeaders, c)
	entry.maskHeaders(entry.ResponseHeaders, c)
	if c == nil || fields == nil {
		entry.Query = ""
		return
	}
	query := strings.Split(entry.Query, "&")
	for i, field := range query {
		if key, decoded, err := queryFieldKey(field); err == nil &&
			(c.IsCredentialField("query", decoded) || slices.Contains(fields.Query, decoded)) {
			query[i] = key + "=" + redacted
		}
	}
	entry.Query = strings.Join(query, "&")
}

func queryFieldKey(field string) (string, string, error) {
	key, _, _ := strings.Cut(field, "=")
	decoded, err := url.QueryUnescape(key)
	return key, decoded, err
}

func (entry *Entry) maskHeaders(headers http.Header, c *contract.Contract) {
	for name, values := range headers {
		mask := staticCredentialHeader(name) || c != nil && (c.IsCredentialField("header", name) ||
			entry.credentials != nil && slices.Contains(entry.credentials.Headers, http.CanonicalHeaderKey(name)))
		switch {
		case mask:
			for i := range values {
				values[i] = redacted
			}
		case c == nil || entry.credentials == nil:
			delete(headers, name)
		}
	}
}

func staticCredentialHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Authorization", "Cookie", "Set-Cookie", "X-Api-Key":
		return true
	}
	return false
}

const (
	bodyLimit  = 64 << 10
	truncation = "...[truncated]"
)

// CaptureBody stores a bounded UTF-8 prefix for recognized text media types.
// Missing, malformed, or oversized types are sniffed. Unknown declared types,
// binary types, and bodies with invalid UTF-8 or NUL use a placeholder.
func CaptureBody(body []byte, contentType string) *string {
	if len(body) == 0 {
		return nil
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(body))
	if mediaType == "" || len(mediaType) > 255 {
		mediaType = detected
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 || !textBody(mediaType) {
		placeholder := fmt.Sprintf("<binary body: %d bytes, %s>", len(body), mediaType)
		return &placeholder
	}
	if len(body) <= bodyLimit {
		text := string(body)
		return &text
	}
	end := bodyLimit - len(truncation)
	for !utf8.RuneStart(body[end]) {
		end--
	}
	text := string(body[:end]) + truncation
	return &text
}

func textBody(mediaType string) bool {
	switch mediaType {
	case "application/json", "application/json-seq", "application/ndjson", "application/x-ndjson",
		"application/xml", "application/yaml", "application/x-yaml", "application/toml",
		"application/javascript", "application/graphql", "application/sql", "application/x-www-form-urlencoded":
		return true
	}
	return strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "+json") ||
		strings.HasSuffix(mediaType, "+xml") || strings.HasSuffix(mediaType, "+yaml")
}
