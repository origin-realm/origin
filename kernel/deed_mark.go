package kernel

import (
	"bytes"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

var emptyHistoryMark = chronos.DeedMark{Digest: spec.DigestOf([]byte("[]"))}

// HistoryMark identifies the canonical array that History would disclose,
// without copying it. As with History, a watchless world or an unverified
// stone discloses empty history and does not distinguish the refusal from an
// empty authorized history. An encoding failure on authorized data is an error.
func (r *Runtime) HistoryMark() (chronos.DeedMark, error) {
	cut := r.captureHistoryCut()
	if cut.stone == nil {
		return emptyHistoryMark, nil
	}
	return cut.stone.DeedPrefixMark(cut.count)
}

type runtimeHistoryCut struct {
	stone *chronos.Ledger
	count int
}

func (r *Runtime) captureHistoryCut() runtimeHistoryCut {
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.refuseWatchlessWorld() != nil {
		return runtimeHistoryCut{}
	}
	stone := r.kernel.stone
	count, err := stone.VerifiedDeedCount()
	if err != nil {
		return runtimeHistoryCut{}
	}

	// A retained prefix never changes, even if another moment appends or
	// the runtime adopts a different stone. As on the History path, encoding
	// can run after releasing the runtime seal.
	return runtimeHistoryCut{stone: stone, count: count}
}

// MatchHistorySuffix checks a nonempty batch against the exact canonical suffix
// of one authorized history cut. It discloses no deeds. If the suffix matches,
// the mark (or its encoding error) describes that same cut, not a later append.
func (r *Runtime) MatchHistorySuffix(from int, batch []chronos.AionDecree) (mark chronos.DeedMark, matched bool, err error) {
	return r.captureHistoryCut().matchSuffix(from, batch)
}

func (cut runtimeHistoryCut) matchSuffix(from int, batch []chronos.AionDecree) (chronos.DeedMark, bool, error) {
	if cut.stone == nil || from < 0 || from > cut.count {
		return chronos.DeedMark{}, false, nil
	}
	length := cut.count - from
	if len(batch) == 0 || len(batch) != length {
		return chronos.DeedMark{}, false, nil
	}
	// The accepted prefix of this stone stays immutable after releasing the
	// runtime seal. A later append may extend DeedsFrom but does not extend
	// what this cut is authorized to compare or certify.
	suffix := cut.stone.DeedsFrom(from)
	if length > len(suffix) {
		return chronos.DeedMark{}, false, nil
	}
	encodedBatch, err := spec.CanonicalBytes(batch)
	if err != nil {
		return chronos.DeedMark{}, false, nil
	}
	encodedSuffix, err := spec.CanonicalBytes(suffix[:length:length])
	if err != nil || !bytes.Equal(encodedBatch, encodedSuffix) {
		return chronos.DeedMark{}, false, nil
	}
	mark, err := cut.stone.DeedPrefixMark(cut.count)
	return mark, true, err
}
