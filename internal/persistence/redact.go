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

// CaptureBody stores a bounded UTF-8 prefix for textual bodies.
// Unknown declared types require a textual charset on an application type.
// shortcut: undeclared media relies on Go's 512-byte sniff, extend detection if a format needs its own signature.
func CaptureBody(body []byte, contentType string) *string {
	if len(body) == 0 {
		return nil
	}
	mediaType, params, _ := mime.ParseMediaType(contentType)
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(body))
	if contentType == "" {
		mediaType = detected
	}
	// Go also uses octet-stream as a fallback for text with control bytes, such as JSON text sequences.
	binarySignature := detected != "application/octet-stream" && detected != "application/xml" && !strings.HasPrefix(detected, "text/")
	if contentType != "" {
		switch detected {
		case "image/bmp", "image/gif", "audio/mpeg", "font/otf", "font/collection", "font/woff", "font/woff2", "application/vnd.ms-fontobject":
			// Short printable signatures need a binary control byte to override declared text.
			binarySignature = slices.ContainsFunc(body, func(b byte) bool {
				return b < ' ' && b != '\t' && b != '\n' && b != '\r' && b != '\f'
			})
		case "application/pdf":
			binarySignature = len(body) >= 9 && body[5] >= '0' && body[5] <= '9' && body[6] == '.' &&
				body[7] >= '0' && body[7] <= '9' && (body[8] == '\n' || body[8] == '\r')
		}
	}
	if binarySignature || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 ||
		len(mediaType) > 255 || !textBody(mediaType, params["charset"]) {
		if mediaType == "" || len(mediaType) > 255 {
			mediaType = detected
		}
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

func textBody(mediaType, charset string) bool {
	switch mediaType {
	case "application/octet-stream", "application/msgpack", "application/x-msgpack", "application/cbor",
		"application/cbor-seq", "application/protobuf", "application/x-protobuf", "application/pdf", "application/zip", "application/wasm":
		return false
	case "application/json", "application/json-seq", "application/ndjson", "application/x-ndjson",
		"application/ecmascript", "application/javascript", "application/x-javascript", "application/graphql",
		"application/sql", "application/toml", "application/yaml", "application/x-yaml", "application/xml",
		"application/x-www-form-urlencoded", "message/rfc822":
		return true
	}
	switch mediaType[strings.LastIndexByte(mediaType, '+')+1:] {
	case "cbor", "cbor-seq", "msgpack", "zip":
		return false
	case "json", "json-seq", "xml", "yaml":
		return true
	}
	return strings.HasPrefix(mediaType, "text/") || strings.HasPrefix(mediaType, "application/") &&
		(strings.EqualFold(charset, "utf-8") || strings.EqualFold(charset, "us-ascii"))
}
