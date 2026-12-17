// Package specdiff compares captured revisions of a Contract.
package specdiff

import "github.com/czen/specmoor/internal/contract"

type Differ interface {
	Compare(base, revision contract.SourceBundle) (Report, error)
}
