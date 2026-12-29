package supervision

import (
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"hash"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// One completedHistory walk, over its own supplied slice. Keep only the SHA
// state of the open canonical array, not any deed, saved digest or prior cut.
type historyFold struct {
	mark HistoryMark
	open historySHA
}

// sha256.New supports binary state snapshots, including on Go 1.23.
type historySHA interface {
	hash.Hash
	encoding.BinaryMarshaler
	encoding.BinaryUnmarshaler
}

// advance consumes a nonempty contiguous batch. Its array with both brackets
// seals the batch; just the elements extend the open array. In particular a
// prefix is not a hash of hashes. Close a snapshot only at an audited cut.
func (f *historyFold) advance(batch []chronos.AionDecree) (spec.Hash, error) {
	raw, err := spec.CanonicalBytes(batch)
	if err != nil {
		return "", err
	}
	digest := spec.DigestOf(raw)
	if f.open == nil {
		f.open = sha256.New().(historySHA)
	} else {
		raw[0] = ',' // CanonicalBytes handed us our own nonempty array.
	}
	f.open.Write(raw[:len(raw)-1])
	saved, err := f.open.MarshalBinary()
	if err != nil {
		panic(err)
	}
	f.open.Write([]byte{']'})
	f.mark = HistoryMark{
		Count:       f.mark.Count + len(batch),
		Digest:      spec.Hash("sha256:" + hex.EncodeToString(f.open.Sum(nil))),
		LastEventID: batch[len(batch)-1].Event.EventID,
	}
	if err := f.open.UnmarshalBinary(saved); err != nil {
		panic(err)
	}
	return digest, nil
}
