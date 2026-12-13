package generator

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
)

var processSeed = newProcessSeed()

func newProcessSeed() int64 {
	for {
		if seed := int64(rand.Uint64()); seed != 0 {
			return seed
		}
	}
}

func attemptSeed(base int64, target Target, attempt int) int64 {
	data := fmt.Appendf(nil, "%d|%s|%d|%s|%d", base, target.Operation.Anchor(), target.Status, target.MediaType, attempt)
	sum := sha256.Sum256(data)
	return int64(binary.BigEndian.Uint64(sum[:8]))
}
