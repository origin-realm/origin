package kernel

// A history percept page is the runtime's door onto the stone's keyed retained
// read: one bounded run of the records whose own percepts carry an exact map
// key, as this runtime is entitled to narrate them.
//
// The storage door in CHRONOS is structural inspection and answers an
// unverified raised journal exactly as Deeds does; this door is the one that
// speaks of those records as a world's history, so it carries the same gates
// History carries — the gaze refusal and the verification fact — and forwards
// nothing until both have passed. The key is a storage predicate: this door
// adds no run filter, no delivery interpretation and no recipient check, and
// the records it narrates are also the records History narrates, in the order
// the stone holds them.

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// HistoryPerceptCursor names a place in the retained v3 slice, the read that
// place belongs to and the authority that read it, twice over.
//
// The inner cursor binds the ledger the storage read began on, the span it
// froze and the exact key it seeks; the outer binding names the Runtime whose
// authority read it. Both are needed. Two runtimes can stand on one ledger
// under one RunID — a resumed runtime beside the live one, a parent beside its
// descendant — and a cursor that named only the ledger would let either narrate
// the other's read. A runtime that adopts another stone keeps its identity and
// loses its place: the inner binding refuses, because the records the cursor
// names are no longer the records the runtime stands on.
//
// A cursor is an immutable process-local value with no serialized or durable
// resume promise. Only the exact zero value begins a new read; every other
// value is a continuation and must carry both bindings — this runtime and a
// nonzero retained cursor — before the storage door is asked anything further.
type HistoryPerceptCursor struct {
	runtime  *Runtime
	retained chronos.RetainedPerceptCursor
}

// HistoryPerceptPageRequest asks for one bounded run of the run's retained
// history that carries one exact percept key.
//
// A zero cursor begins a new read at the stone's current end, optionally
// anchored by After. A nonzero cursor continues its own read, and then After
// must be empty and the Key must repeat the exact key that read began with: the
// storage door binds the key into the cursor, so a continuation can never
// quietly switch predicates.
type HistoryPerceptPageRequest struct {
	Key    string
	After  spec.EventID
	Cursor HistoryPerceptCursor
	Limit  int
}

// HistoryPerceptPage is one bounded answer over the retained v3 slice, selected
// by one exact percept key, as this runtime is entitled to narrate it. Every
// value in it is owned: mutating a returned record, anchor or slice changes
// nothing carved, nothing a later page returns and nothing the runtime will
// narrate.
type HistoryPerceptPage struct {
	// Anchor is the owned copy of the record named by After, when one was
	// requested and found. It need not carry the requested key.
	Anchor *chronos.AionDecree

	// Deeds are owned copies of the selected retained records, in the order
	// inscribed.
	Deeds []chronos.AionDecree

	// Next continues this read under this runtime. It remains a bound
	// terminal cursor at Done, including on an empty stone.
	Next HistoryPerceptCursor

	// Stats counts what the page visited, skipped and copied.
	Stats chronos.RetainedPerceptPageStats

	// Done reports that the page reached the end this read captured.
	Done bool
}

// ReadLatestPerceptDeed selects the newest record in visible history that
// carries self's key. The caller must validate that record's delivery, not
// fall back to an older record when its run or standing differs.
func (r *Runtime) ReadLatestPerceptDeed(self spec.SelfID) (chronos.AionDecree, bool) {
	if r == nil {
		return chronos.AionDecree{}, false
	}
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.refuseWatchlessWorld() != nil {
		return chronos.AionDecree{}, false
	}
	return r.kernel.stone.LatestVerifiedPerceptDeed(string(self))
}

// ReadHistoryPerceptPage returns one bounded run of this run's retained
// history carrying one exact percept key.
//
// Every unmet condition refuses and none is skipped silently, in the order
// History asks them: the world must not have declared that nothing watches, and
// the stone must be verified — born live in this process, or marked by a
// successful verification replay. Then the exact zero cursor may begin a read,
// and every other cursor must carry both bindings: this runtime and a nonzero
// retained cursor. A cursor from another runtime refuses even when both stand
// on one ledger under one RunID; a cursor missing either half refuses as
// malformed rather than being restarted; a key that is not the one its cursor
// was read for refuses; and a cursor whose ledger is no longer the runtime's
// stone refuses because its place is gone. The storage door's own refusals —
// the limit, the span, the anchor — pass through unchanged.
//
// A refusal exposes no page, anchor, retained count or record, and changes
// nothing: not the cursor, the ledger, the ring, the journal, the verification
// fact or the world. The gates are the ones History already asks, and they are
// asked on every call, terminal and empty requests included: a page is never
// served from an entitlement an earlier call observed, and a storage read never
// grants or implies one.
func (r *Runtime) ReadHistoryPerceptPage(request HistoryPerceptPageRequest) (HistoryPerceptPage, error) {
	if r == nil {
		return HistoryPerceptPage{}, errVoidHistoryRuntime
	}

	// The runtime lock is taken first and the stone's read lock second, the
	// order History already holds. Nothing here reaches back through a door
	// that would take either lock again.
	r.seal.Lock()
	defer r.seal.Unlock()

	if err := r.refuseWatchlessWorld(); err != nil {
		return HistoryPerceptPage{}, err
	}
	if err := r.kernel.stone.RequireVerifiedHistory(); err != nil {
		return HistoryPerceptPage{}, err
	}

	// Only the exact zero cursor starts a read. Anything else is a
	// continuation, and a continuation must carry both of its bindings before
	// the storage door is asked to trust its place: stripping either half would
	// otherwise restart this runtime's read, or let it narrate a place another
	// runtime read.
	if request.Cursor != (HistoryPerceptCursor{}) {
		if request.Cursor.runtime != r {
			return HistoryPerceptPage{}, fmt.Errorf("%w: the cursor was read by another runtime",
				chronos.ErrRetainedPageCursor)
		}
		if request.Cursor.retained == (chronos.RetainedPerceptCursor{}) {
			return HistoryPerceptPage{}, fmt.Errorf("%w: the cursor carries a runtime but no retained place",
				chronos.ErrRetainedPageCursor)
		}
	}

	page, err := r.kernel.stone.ReadRetainedPerceptPage(chronos.RetainedPerceptPageRequest{
		Key:    request.Key,
		After:  request.After,
		Cursor: request.Cursor.retained,
		Limit:  request.Limit,
	})
	if err != nil {
		return HistoryPerceptPage{}, err
	}

	return HistoryPerceptPage{
		Anchor: page.Anchor,
		Deeds:  page.Deeds,
		Next:   HistoryPerceptCursor{runtime: r, retained: page.Next},
		Stats:  page.Stats,
		Done:   page.Done,
	}, nil
}
