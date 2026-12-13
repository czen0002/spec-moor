package generator

import (
	"bytes"
	"maps"
	"slices"
)

func (e Examples) selectBody(preferred string) (body []byte, honored string) {
	if preferred != "" && e.Named[preferred] != nil {
		return bytes.Clone(e.Named[preferred]), preferred
	}
	if e.Singular != nil {
		return bytes.Clone(e.Singular), ""
	}
	for _, name := range slices.Sorted(maps.Keys(e.Named)) {
		if e.Named[name] != nil {
			return bytes.Clone(e.Named[name]), ""
		}
	}
	return nil, ""
}
