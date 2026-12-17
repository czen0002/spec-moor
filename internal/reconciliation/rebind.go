package reconciliation

import (
	"cmp"
	"slices"
	"strings"

	"github.com/czen/specmoor/internal/contract"
)

const (
	sameMethodAndFinalSegment = iota
	sameMethod
	sharedPathSuffix
)

type rebindCandidate struct {
	anchor       string
	rank         int
	pathDistance float64
	suffixLength int
}

func suggestions(candidate, baseline *contract.Contract, anchor string) []string {
	anchors := []string{}
	method, path, pathAnchor := strings.Cut(anchor, " ")
	if !pathAnchor {
		if baseline == nil {
			return anchors
		}
		op, found := baseline.OperationByID(anchor)
		if !found {
			return anchors
		}
		method, path = op.Method(), op.Path()
	}

	segments := pathSegments(path)
	var ranked []rebindCandidate
	for op := range candidate.Operations() {
		suffix := len(segments)
		if path != op.Path() {
			suffix = commonSuffix(segments, pathSegments(op.Path()))
		}
		match := rebindCandidate{anchor: op.Anchor()}
		switch {
		case op.Method() == method && suffix > 0:
			match.rank = sameMethodAndFinalSegment
		case op.Method() == method:
			match.rank = sameMethod
			match.pathDistance = normalizedPathDistance(path, op.Path())
		case suffix > 0:
			match.rank = sharedPathSuffix
			match.suffixLength = suffix
		default:
			continue
		}
		ranked = append(ranked, match)
	}
	slices.SortFunc(ranked, func(a, b rebindCandidate) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.pathDistance, b.pathDistance),
			cmp.Compare(b.suffixLength, a.suffixLength), cmp.Compare(a.anchor, b.anchor))
	})
	for _, match := range ranked[:min(3, len(ranked))] {
		anchors = append(anchors, match.anchor)
	}
	return anchors
}

func pathSegments(path string) []string {
	return strings.Split(strings.TrimPrefix(path, "/"), "/")
}

func commonSuffix(a, b []string) int {
	count := 0
	hasNonEmptySegment := false
	for count < min(len(a), len(b)) && a[len(a)-1-count] == b[len(b)-1-count] {
		hasNonEmptySegment = hasNonEmptySegment || a[len(a)-1-count] != ""
		count++
	}
	if !hasNonEmptySegment {
		return 0
	}
	return count
}

func normalizedPathDistance(a, b string) float64 {
	left, right := []rune(a), []rune(b)
	row := make([]int, len(right)+1)
	for j := range row {
		row[j] = j
	}
	for i, leftChar := range left {
		diagonal := row[0]
		row[0] = i + 1
		for j, rightChar := range right {
			replacement := diagonal
			if leftChar != rightChar {
				replacement++
			}
			diagonal = row[j+1]
			row[j+1] = min(diagonal+1, row[j]+1, replacement)
		}
	}
	return float64(row[len(right)]) / float64(max(len(left), len(right)))
}
