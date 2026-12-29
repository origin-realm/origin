package chronos

import (
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"fmt"
	"hash"
	"slices"
	"sync"

	"github.com/origin-realm/origin/proto/spec"
)

// DeedMark describes a retained prefix of aion-mode deeds. Digest seals the
// canonical JSON array of those deeds (including [] for the empty prefix),
// not the journal's physical bytes. This is storage evidence, not replay
// verification, and includes all runs on the ledger just as Deeds does.
type DeedMark struct {
	Count       int
	Digest      spec.Hash
	LastEventID spec.EventID
}

// DeedHeadMark reports one snapshot of the entire retained deed prefix,
// without making a detached copy of every deed. The first call folds the
// retained deeds; subsequent calls fold only the newly observed suffix.
func (l *Ledger) DeedHeadMark() (DeedMark, error) {
	l.seal.RLock()
	deeds := l.deeds
	l.seal.RUnlock()
	return l.deedMarks.mark(deeds)
}

// DeedPrefixMark reports the requested count of retained deeds, in inscription
// order. A count outside [0, DeedCount()] is refused rather than clamped.
func (l *Ledger) DeedPrefixMark(count int) (DeedMark, error) {
	l.seal.RLock()
	total := len(l.deeds)
	if count < 0 || count > total {
		l.seal.RUnlock()
		return DeedMark{}, fmt.Errorf("chronos: deed prefix count %d outside [0, %d]", count, total)
	}
	deeds := l.deeds[:count]
	l.seal.RUnlock()
	return l.deedMarks.mark(deeds)
}

type deedMarkSHA interface {
	hash.Hash
	encoding.BinaryMarshaler
	encoding.BinaryUnmarshaler
}

type deedMarkCache struct {
	mu      sync.Mutex
	open    deedMarkSHA
	scratch deedMarkSHA
	roots   [][sha256.Size]byte
}

var emptyDeedMarkDigest = spec.DigestOf([]byte("[]"))

func (c *deedMarkCache) mark(deeds []AionDecree) (DeedMark, error) {
	if len(deeds) == 0 {
		return DeedMark{Digest: emptyDeedMarkDigest}, nil
	}

	// The snapshot header was taken under the ledger lock. Retained entries
	// are owned and never replaced or edited, so hashing need not hold that
	// lock while an independent appender extends the slice.
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		// sha256.New documents binary state support. The scratch hash closes
		// each array without adding that bracket to the running prefix.
		c.open = sha256.New().(deedMarkSHA)
		c.scratch = sha256.New().(deedMarkSHA)
		c.open.Write([]byte{'['})
	}
	c.roots = slices.Grow(c.roots, max(0, len(deeds)-len(c.roots)))
	for i := len(c.roots); i < len(deeds); i++ {
		encoded, err := spec.CanonicalBytes(&deeds[i])
		if err != nil {
			return DeedMark{}, fmt.Errorf("chronos: canonical deed at position %d: %w", i+1, err)
		}
		if i != 0 {
			c.open.Write([]byte{','})
		}
		c.open.Write(encoded)
		state, err := c.open.MarshalBinary()
		if err == nil {
			err = c.scratch.UnmarshalBinary(state)
		}
		if err != nil {
			// The open prefix advanced but its closed root was not added.
			// Discard this derived cache rather than double-hash a deed.
			c.open, c.scratch, c.roots = nil, nil, nil
			return DeedMark{}, fmt.Errorf("chronos: close canonical deed prefix at position %d: %w", i+1, err)
		}
		c.scratch.Write([]byte{']'})
		c.roots = append(c.roots, [sha256.Size]byte{})
		c.scratch.Sum(c.roots[i][:0])
	}
	root := c.roots[len(deeds)-1]
	var rendered [len("sha256:") + 2*sha256.Size]byte
	copy(rendered[:], "sha256:")
	hex.Encode(rendered[len("sha256:"):], root[:])
	return DeedMark{
		Count:       len(deeds),
		Digest:      spec.Hash(rendered[:]),
		LastEventID: deeds[len(deeds)-1].Event.EventID,
	}, nil
}
