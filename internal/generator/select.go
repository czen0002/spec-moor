package generator

import (
	"bytes"
	"maps"
	"slices"
)

func (e Examples) defaultBody() []byte {
	body, _ := e.defaultExample(false)
	return body
}

func (e Examples) defaultExample(includeUnencodable bool) ([]byte, bool) {
	if e.Singular != nil || includeUnencodable && e.SingularPresent {
		return bytes.Clone(e.Singular), true
	}
	for _, name := range slices.Sorted(maps.Keys(e.Named)) {
		if body := e.Named[name]; body != nil || includeUnencodable {
			return bytes.Clone(body), true
		}
	}
	return nil, false
}
