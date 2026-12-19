package runtime

import (
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
)

// Snapshot holds one candidate's immutable inputs and compiled response evaluator.
type Snapshot struct {
	contract *contract.Contract
	evaluate func(*http.Request, contract.RequestMatch, []byte, generator.Preference) Response
	close    func()
}

func NewSnapshot(c *contract.Contract, evaluate func(*http.Request, contract.RequestMatch, []byte, generator.Preference) Response, release func()) *Snapshot {
	return &Snapshot{contract: c, evaluate: evaluate, close: sync.OnceFunc(release)}
}

func (s *Snapshot) Contract() *contract.Contract { return s.contract }

// Close releases a candidate that has not been transferred to a Holder.
func (s *Snapshot) Close() { s.close() }

type snapshotReference struct {
	snapshot *Snapshot
	refs     atomic.Int64
}

func (r *snapshotReference) release() {
	if r != nil && r.refs.Add(-1) == 0 {
		r.snapshot.Close()
	}
}

// Holder publishes Snapshots while letting displaced Snapshots drain their leases.
type Holder struct {
	mu     sync.Mutex
	active *snapshotReference
	closed bool
}

func (h *Holder) Acquire() (*Snapshot, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.active == nil {
		return nil, nil, false
	}
	active := h.active
	active.refs.Add(1)
	return active.snapshot, sync.OnceFunc(active.release), true
}

// Swap transfers ownership of an unpublished candidate on success.
func (h *Holder) Swap(candidate *Snapshot) bool {
	h.mu.Lock()
	if h.closed || candidate == nil {
		h.mu.Unlock()
		return false
	}
	previous := h.active
	h.active = &snapshotReference{snapshot: candidate}
	h.active.refs.Store(1)
	h.mu.Unlock()
	previous.release()
	return true
}

// Close prevents new leases and lets the active Snapshot drain.
func (h *Holder) Close() {
	h.mu.Lock()
	active := h.active
	h.active, h.closed = nil, true
	h.mu.Unlock()
	active.release()
}
