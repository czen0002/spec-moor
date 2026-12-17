package contract

import (
	"net/url"
	"strings"
)

// IsLocalReferenceURI reports whether the URI contains only a local path and fragment.
func IsLocalReferenceURI(uri *url.URL) bool {
	return uri.Scheme == "" && uri.Host == "" && uri.User == nil &&
		uri.Opaque == "" && !uri.ForceQuery && uri.RawQuery == "" &&
		!strings.ContainsRune(uri.Path, '\x00') && !strings.HasPrefix(uri.Path, "\\") &&
		!strings.HasPrefix(strings.ReplaceAll(uri.Path, "\\", "/"), "//")
}
