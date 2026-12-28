package commands

import (
	"encoding/base64"
	"encoding/json"
	"mime"
	"strings"
	"unicode/utf8"
)

func reportBody(contentType string, data []byte) (any, string) {
	if data == nil {
		return nil, ""
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if utf8.Valid(data) {
		switch {
		case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
			if json.Valid(data) {
				return json.RawMessage(data), ""
			}
		case strings.HasPrefix(mediaType, "text/"):
			return string(data), ""
		}
	}
	return base64.StdEncoding.EncodeToString(data), "base64"
}
