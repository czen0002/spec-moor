// Package specdiff compares captured revisions of a Contract.
package specdiff

import (
	"errors"

	"github.com/czen/specmoor/internal/contract"
)

var ErrBaselineParse = errors.New("could not parse baseline Contract")

type Differ interface {
	Compare(base, revision contract.SourceBundle) (Report, error)
}
