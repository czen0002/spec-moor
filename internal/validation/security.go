package validation

import (
	"net/http"
	"strings"

	"github.com/czen/specmoor/internal/contract"
)

func hasCredentials(request *http.Request, alternatives [][]contract.SecurityScheme) bool {
	if len(alternatives) == 0 {
		return true
	}
	for _, schemes := range alternatives {
		present := true
		for _, scheme := range schemes {
			if !hasCredential(request, scheme) {
				present = false
				break
			}
		}
		if present {
			return true
		}
	}
	return false
}

func hasCredential(request *http.Request, scheme contract.SecurityScheme) bool {
	switch scheme.Type {
	case "http":
		if strings.EqualFold(scheme.Scheme, "basic") || strings.EqualFold(scheme.Scheme, "bearer") {
			return hasAuthorization(request, scheme.Scheme)
		}
	case "oauth2", "openIdConnect":
		return hasAuthorization(request, "Bearer")
	case "apiKey":
		switch scheme.In {
		case "header":
			return anyNonblank(request.Header.Values(scheme.Name))
		case "query":
			return anyNonblank(request.URL.Query()[scheme.Name])
		case "cookie":
			for _, cookie := range request.CookiesNamed(scheme.Name) {
				if strings.TrimSpace(cookie.Value) != "" {
					return true
				}
			}
		}
	}
	return false
}

func hasAuthorization(request *http.Request, scheme string) bool {
	for _, value := range request.Header.Values("Authorization") {
		value = strings.TrimSpace(value)
		separator := strings.IndexAny(value, " \t")
		if separator >= 0 && strings.EqualFold(value[:separator], scheme) && strings.TrimSpace(value[separator:]) != "" {
			return true
		}
	}
	return false
}

func anyNonblank(values []string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}
