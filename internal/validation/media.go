package validation

import (
	"mime"
	"strings"
)

// FindResponseMediaType resolves the concrete wire Content-Type to the
// most specific media declaration. The returned key retains Contract spelling.
func FindResponseMediaType(declarations []string, contentType string) string {
	wire, ok := parseConcreteMedia(contentType)
	if !ok {
		return ""
	}
	best := mediaRange{rank: noMediaMatch}
	var key string
	for _, declaration := range declarations {
		candidate, ok := parseMediaRange(declaration)
		if ok && candidate.matches(wire) && candidate.moreSpecificThan(best) {
			key, best = declaration, candidate
		}
	}
	return key
}

type concreteMedia struct {
	raw        string
	mediaType  string
	parameters map[string]string
}

func parseConcreteMedia(raw string) (concreteMedia, bool) {
	mediaType, parameters, err := mime.ParseMediaType(raw)
	if err != nil || !strings.Contains(mediaType, "/") || strings.Contains(mediaType, "*") {
		return concreteMedia{}, false
	}
	return concreteMedia{raw: raw, mediaType: mediaType, parameters: parameters}, true
}

const (
	noMediaMatch = iota - 1
	anyMedia
	subtypeRange
	typeRange
	suffixRange
	exactMedia
)

type mediaRange struct {
	mediaType  string
	primary    string
	subtype    string
	parameters map[string]string
	rank       int
}

func parseMediaRange(raw string) (mediaRange, bool) {
	mediaType, parameters, err := mime.ParseMediaType(raw)
	primary, subtype, ok := strings.Cut(mediaType, "/")
	if err != nil || !ok {
		return mediaRange{}, false
	}
	rangeType := mediaRange{mediaType: mediaType, primary: primary, subtype: subtype, parameters: parameters}
	switch {
	case primary == "*" && subtype == "*":
		rangeType.rank = anyMedia
	case primary == "*" && !strings.Contains(subtype, "*"):
		rangeType.rank = subtypeRange
	case strings.Contains(primary, "*"):
		return mediaRange{}, false
	case subtype == "*":
		rangeType.rank = typeRange
	case strings.HasPrefix(subtype, "*+") && !strings.Contains(subtype[1:], "*"):
		rangeType.rank = suffixRange
	case strings.Contains(subtype, "*"):
		return mediaRange{}, false
	default:
		rangeType.rank = exactMedia
	}
	return rangeType, true
}

func (r mediaRange) matches(offer concreteMedia) bool {
	primary, subtype, _ := strings.Cut(offer.mediaType, "/")
	switch r.rank {
	case exactMedia:
		if r.mediaType != offer.mediaType {
			return false
		}
	case suffixRange:
		if primary != r.primary || !strings.HasSuffix(subtype, r.subtype[1:]) {
			return false
		}
	case typeRange:
		if primary != r.primary {
			return false
		}
	case subtypeRange:
		if subtype != r.subtype {
			return false
		}
	}
	for key, value := range r.parameters {
		got, ok := offer.parameters[key]
		if !ok || got != value && (key != "charset" || !strings.EqualFold(got, value)) {
			return false
		}
	}
	return true
}

func (r mediaRange) moreSpecificThan(other mediaRange) bool {
	if r.rank != other.rank {
		return r.rank > other.rank
	}
	return len(r.parameters) > len(other.parameters)
}
