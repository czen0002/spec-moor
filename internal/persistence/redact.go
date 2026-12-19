package persistence

import (
	"bytes"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/czen/specmoor/internal/contract"
)

const redacted = "[REDACTED]"

// MaskCredentials also suppresses fields that cannot be classified without a Contract.
func (entry *Entry) MaskCredentials(c *contract.Contract) {
	maskHeaders(entry.RequestHeaders, c)
	maskHeaders(entry.ResponseHeaders, c)
	if c == nil {
		entry.Query = ""
		return
	}
	fields := strings.Split(entry.Query, "&")
	for i, field := range fields {
		key, _, _ := strings.Cut(field, "=")
		if decoded, err := url.QueryUnescape(key); err == nil && c.IsCredentialField("query", decoded) {
			fields[i] = key + "=" + redacted
		}
	}
	entry.Query = strings.Join(fields, "&")
}

func maskHeaders(headers http.Header, c *contract.Contract) {
	for name, values := range headers {
		switch {
		case staticCredentialHeader(name), c != nil && c.IsCredentialField("header", name):
			for i := range values {
				values[i] = redacted
			}
		case c == nil:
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

// CaptureBody stores a UTF-8 prefix within the per-direction cap.
func CaptureBody(body []byte, contentType string) *string {
	if len(body) == 0 {
		return nil
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(body))
	if mediaType == "" || len(mediaType) > 255 {
		mediaType = detected
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 || !textBody(mediaType, detected) {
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

func textBody(mediaType, detected string) bool {
	switch mediaType {
	case "application/json", "application/xml", "application/yaml", "application/x-www-form-urlencoded":
		return true
	case "application/octet-stream":
		return false
	}
	return strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "+json") ||
		strings.HasSuffix(mediaType, "+xml") || strings.HasSuffix(mediaType, "+yaml") ||
		(strings.HasPrefix(mediaType, "application/") && strings.HasPrefix(detected, "text/"))
}
