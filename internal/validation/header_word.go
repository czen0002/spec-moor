package validation

import "strings"

// ParseHeaderWord reads one HTTP token or quoted-string and returns the unconsumed suffix.
func ParseHeaderWord(input string) (value, rest string, ok bool) {
	if !strings.HasPrefix(input, `"`) {
		end := headerTokenLength(input)
		return input[:end], input[end:], end != 0
	}
	var decoded strings.Builder
	for i := 1; i < len(input); i++ {
		c := input[i]
		switch c {
		case '"':
			return decoded.String(), input[i+1:], true
		case '\\':
			i++
			if i == len(input) {
				return "", "", false
			}
			c = input[i]
		}
		if !isQuotedHeaderByte(c) {
			return "", "", false
		}
		decoded.WriteByte(c)
	}
	return "", "", false
}

// FormatHeaderWord encodes a nonempty HTTP token or quoted-string, or returns empty if invalid.
func FormatHeaderWord(value string) string {
	if headerTokenLength(value) == len(value) {
		return value
	}
	var quoted strings.Builder
	quoted.WriteByte('"')
	for i := range len(value) {
		c := value[i]
		if !isQuotedHeaderByte(c) {
			return ""
		}
		if c == '"' || c == '\\' {
			quoted.WriteByte('\\')
		}
		quoted.WriteByte(c)
	}
	quoted.WriteByte('"')
	return quoted.String()
}

func headerTokenLength(s string) int {
	end := strings.IndexFunc(s, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' ||
			strings.ContainsRune("!#$%&'*+-.^_`|~", r))
	})
	if end < 0 {
		return len(s)
	}
	return end
}

func isQuotedHeaderByte(c byte) bool {
	return c == '\t' || c >= ' ' && c != 0x7f
}
