package generator

import (
	"bytes"
	"maps"
	"slices"
)

func (e Examples) defaultBody() []byte {
	if e.Singular != nil {
		return bytes.Clone(e.Singular)
	}
	for _, name := range slices.Sorted(maps.Keys(e.Named)) {
		if e.Named[name] != nil {
			return bytes.Clone(e.Named[name])
		}
	}
	return nil
}
