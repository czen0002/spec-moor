package contract

import (
	"crypto/sha256"
	"encoding/binary"
	"maps"
	"slices"
)

// SourceBundle holds exact input bytes indexed by the loader's canonical file identities.
type SourceBundle struct {
	root   string
	files  map[string][]byte
	digest [sha256.Size]byte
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
