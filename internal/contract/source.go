package contract

import (
	"crypto/sha256"
	"encoding/binary"
	"maps"
	"slices"
)

// SourceBundle holds exact input bytes indexed by the loader's canonical file identities.
type SourceBundle struct {
	root     string
	files    map[string][]byte
	digest   [sha256.Size]byte
	resolved map[string]ResolvedSource
}

func NewSourceBundle(root string, files map[string][]byte) SourceBundle {
	bundle := SourceBundle{root: root, files: make(map[string][]byte, len(files))}
	hash := sha256.New()
	write := func(value []byte) {
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(value))))
		hash.Write(value)
	}
	write([]byte(root))
	for _, path := range slices.Sorted(maps.Keys(files)) {
		data := slices.Clone(files[path])
		bundle.files[path] = data
		write([]byte(path))
		write(data)
	}
	copy(bundle.digest[:], hash.Sum(nil))
	return bundle
}

func (b SourceBundle) Root() string              { return b.root }
func (b SourceBundle) Digest() [sha256.Size]byte { return b.digest }
func (b SourceBundle) Paths() []string           { return slices.Sorted(maps.Keys(b.files)) }

func (b SourceBundle) Bytes(path string) ([]byte, bool) {
	data, ok := b.files[path]
	return slices.Clone(data), ok
}

// SourcePosition identifies a location within a captured source file.
type SourcePosition struct {
	Line, Column int
}

// ResolvedSource expresses contextual references in physical file coordinates.
type ResolvedSource struct {
	Data      []byte
	Positions map[SourcePosition]SourcePosition
}

// WithResolvedSources adds the loader's resolved source views without changing the captured bytes.
func (b SourceBundle) WithResolvedSources(sources map[string]ResolvedSource) SourceBundle {
	b.resolved = make(map[string]ResolvedSource, len(sources))
	for path, source := range sources {
		b.resolved[path] = ResolvedSource{Data: slices.Clone(source.Data), Positions: maps.Clone(source.Positions)}
	}
	return b
}

func (b SourceBundle) ResolvedBytes(path string) ([]byte, bool) {
	if source, ok := b.resolved[path]; ok {
		return slices.Clone(source.Data), true
	}
	return b.Bytes(path)
}

func (b SourceBundle) OriginalPosition(path string, position SourcePosition) SourcePosition {
	if original, ok := b.resolved[path].Positions[position]; ok {
		return original
	}
	return position
}
