package validation

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/config"
	"github.com/czen/specmoor/internal/contract"
)

// RuleRepresentation describes a fixed Rule. A nil RuleRepresentation selects
// from the Contract's representations for the chosen status.
type RuleRepresentation struct {
	HasBody   bool
	MediaType string
}

type RepresentationResult struct {
	MediaType  string
	Violations []Violation
	Problem    *Problem
	Err        error
}

const unacceptableResponseMedia = "The selected response offers no acceptable media type."

// ErrAmbiguousRuleMediaType identifies a fixed response that needs an explicit Content-Type.
var ErrAmbiguousRuleMediaType = errors.New("the Rule must specify its response media type")

// NegotiateResponse applies inbound Accept policy after the wire status is
// selected. An empty media type means there is no Content-Type to send.
func NegotiateResponse(op *contract.Operation, selection contract.ResponseSelection, accept []string, mode config.ValidationMode, rule *RuleRepresentation) RepresentationResult {
	if !op.ResponseAllowsBody(selection.Status) || rule != nil && !rule.HasBody {
		return RepresentationResult{}
	}
	mediaTypes := selection.Declaration.MediaTypes
	if rule != nil {
		switch {
		case rule.MediaType != "":
			if _, ok := parseConcreteMedia(rule.MediaType); !ok {
				return RepresentationResult{Err: errors.New("the Rule requires a concrete response media type")}
			}
			mediaTypes = []string{rule.MediaType}
		case len(mediaTypes) > 1:
			return RepresentationResult{Err: ErrAmbiguousRuleMediaType}
		}
	}
	offers := make([]concreteMedia, 0, len(mediaTypes))
	for _, mediaType := range mediaTypes {
		if offer, ok := parseConcreteMedia(mediaType); ok {
			offers = append(offers, offer)
		}
	}
	if len(offers) == 0 {
		return RepresentationResult{}
	}
	if mode == config.Disabled || len(accept) == 0 {
		return RepresentationResult{MediaType: preferredMedia(offers)}
	}

	if selected := selectAcceptedMedia(offers, accept); selected != "" {
		return RepresentationResult{MediaType: selected}
	}
	violations := []Violation{{
		Kind: AcceptViolation, Direction: InboundDirection, Reason: unacceptableResponseMedia,
	}}
	if mode == config.Warning {
		return RepresentationResult{MediaType: offers[0].raw, Violations: violations}
	}
	return RepresentationResult{
		Violations: violations, Problem: requestProblem(http.StatusNotAcceptable, op, violations),
	}
}

func preferredMedia(offers []concreteMedia) string {
	best := offers[0]
	for _, offer := range offers[1:] {
		if offer.preference() > best.preference() {
			best = offer
		}
	}
	return best.raw
}

func (m concreteMedia) preference() int {
	switch {
	case m.mediaType == "application/json":
		return 2
	case strings.HasSuffix(m.mediaType, "+json"):
		return 1
	default:
		return 0
	}
}

type acceptRange struct {
	mediaRange
	quality int
}

func selectAcceptedMedia(offers []concreteMedia, header []string) string {
	ranges := parseAccept(header)
	var best concreteMedia
	bestRange := acceptRange{}
	for _, offer := range offers {
		match := acceptRange{mediaRange: mediaRange{rank: noMediaMatch}}
		for _, candidate := range ranges {
			if !candidate.matches(offer) {
				continue
			}
			if candidate.moreSpecificThan(match.mediaRange) ||
				!match.moreSpecificThan(candidate.mediaRange) && candidate.quality > match.quality {
				match = candidate
			}
		}
		if match.quality == 0 || match.quality < bestRange.quality {
			continue
		}
		if match.quality > bestRange.quality || match.moreSpecificThan(bestRange.mediaRange) ||
			match.rank == anyMedia && bestRange.rank == anyMedia && len(match.parameters) == 0 &&
				len(bestRange.parameters) == 0 && offer.preference() > best.preference() {
			best, bestRange = offer, match
		}
	}
	return best.raw
}

func parseAccept(header []string) []acceptRange {
	var ranges []acceptRange
	for _, line := range header {
		for _, entry := range SplitHeaderList(line) {
			media, ok := parseMediaRange(entry)
			if !ok || media.rank == subtypeRange || media.rank == suffixRange {
				continue
			}
			quality := 1000
			if weight, present := media.parameters["q"]; present {
				quality, ok = parseQuality(weight)
				if !ok {
					continue
				}
				delete(media.parameters, "q")
			}
			ranges = append(ranges, acceptRange{mediaRange: media, quality: quality})
		}
	}
	return ranges
}

// SplitHeaderList splits an HTTP field value at commas outside quoted values.
func SplitHeaderList(line string) []string {
	var entries []string
	var quoted, escaped bool
	start := 0
	for index, char := range line {
		switch {
		case escaped:
			escaped = false
		case quoted && char == '\\':
			escaped = true
		case char == '"':
			quoted = !quoted
		case !quoted && char == ',':
			entries = append(entries, line[start:index])
			start = index + 1
		}
	}
	return append(entries, line[start:])
}

func parseQuality(weight string) (int, bool) {
	whole, fraction, _ := strings.Cut(weight, ".")
	if whole != "0" && whole != "1" || len(fraction) > 3 {
		return 0, false
	}
	for _, digit := range fraction {
		if digit < '0' || digit > '9' || whole == "1" && digit != '0' {
			return 0, false
		}
	}
	thousandths, _ := strconv.Atoi(whole + fraction + strings.Repeat("0", 3-len(fraction)))
	return thousandths, true
}
