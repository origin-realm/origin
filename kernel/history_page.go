package kernel

// A history page is the runtime's door onto the stone's own bounded retained
// read. The storage door in CHRONOS is structural inspection and answers an
// unverified raised journal exactly as Deeds does; this door is the one that
// speaks of those records as a world's history, so it carries the same gates
// History carries — the gaze refusal and the verification fact — and forwards
// nothing until both have passed.
//
// History answers with the whole retained slice and has no error to refuse
// with, so a refused read is an empty answer. A page can be refused by name,
// and its caller can act on the difference: the storage bound, the anchor and
// the cursor are the runtime's, while the authority to narrate them is the
// host's.

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// errVoidHistoryRuntime answers a call on no runtime at all. Like the storage
// door's void-stone refusal, this is the caller's input to correct rather than
// a condition to panic over.
var errVoidHistoryRuntime = errors.New("kernel: a void runtime keeps no history page")

// ReadHistoryDeed reads one indexed record through the same authority gates
// as History. An event identity names a candidate within this exact stone.
func (r *Runtime) ReadHistoryDeed(event spec.EventID) (chronos.AionDecree, bool) {
	if r == nil || event == "" {
		return chronos.AionDecree{}, false
	}
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.refuseWatchlessWorld() != nil || r.kernel.stone.RequireVerifiedHistory() != nil {
		return chronos.AionDecree{}, false
	}
	return r.kernel.stone.CarvedDeed(event)
}

// HistoryCursor names a place in the retained v3 slice and the read it
// belongs to, twice over.
//
// The inner cursor binds the ledger the storage read began on; the outer
// binding names the Runtime whose authority read it. Both are needed. Two
// runtimes can stand on one ledger under one RunID — a resumed runtime beside
// the live one, a parent beside its descendant — and a cursor that named only
// the ledger would let either narrate the other's read. A runtime that adopts
// another stone keeps its identity and loses its place: the inner binding
// refuses, because the records the cursor names are no longer the records the
// runtime stands on.
//
// A cursor is an immutable process-local value with no serialized or durable
// resume promise. Only the exact zero value begins a new read; every other
// value is a continuation and must carry both bindings — this runtime and a
// nonzero retained cursor — before the storage door is asked anything further.
// Copies may be retried; the same input cursor returns the same slice of the
// same fixed retained prefix.
type HistoryCursor struct {
	runtime  *Runtime
	retained chronos.RetainedCursor
}

// HistoryPageRequest asks for one bounded run of the run's retained history.
//
// A zero cursor begins a new read at the stone's current end, optionally
// anchored by After. A nonzero cursor continues its own read, and then After
// must be empty.
type HistoryPageRequest struct {
	After  spec.EventID
	Cursor HistoryCursor
	Limit  int
}

// HistoryPage is one bounded answer over the retained v3 slice, as this
// runtime is entitled to narrate it. Every value in it is owned: mutating a
// returned record, anchor or slice changes nothing carved, nothing a later
// page returns and nothing the runtime will narrate.
type HistoryPage struct {
	// Anchor is the owned copy of the record named by After, when one was
	// requested and found. It is not one of the returned deeds.
	Anchor *chronos.AionDecree

	// Deeds are owned copies of the adjacent retained records this page
	// returns, in the order inscribed.
	Deeds []chronos.AionDecree

	// Next continues this read under this runtime. It remains a bound
	// terminal cursor at Done, including on an empty stone.
	Next HistoryCursor

	// Stats counts what the page visited and copied.
	Stats chronos.RetainedPageStats

	// Done reports that the page reached the end this read captured.
	Done bool
}

// VerifiedJournalHistory keeps one replay-authorized, immutable physical
// snapshot. Its pages and prefix anchors are read from the same ledger.
// Opening requires a fresh, in-memory replay runtime for the requested world.
type VerifiedJournalHistory struct {
	replay *Runtime
	stone  *chronos.Ledger
}

func OpenVerifiedJournalHistory(path string, replay *Runtime) (*VerifiedJournalHistory, error) {
	if err := checkHistoryTarget(replay); err != nil {
		return nil, err
	}
	source, err := chronos.InspectAnchoredJournal(path)
	if err != nil {
		return nil, err
	}
	return verifyHistory(source, replay, replay.realm.GenesisCheckpoint())
}

func checkHistoryTarget(replay *Runtime) error {
	if replay == nil || replay.realm == nil {
		return errVoidHistoryRuntime
	}
	replay.seal.Lock()
	persistent := replay.kernel.stone.HasWritableJournal()
	replay.seal.Unlock()
	if persistent {
		return errors.New("kernel: opening verified journal history requires an in-memory replay runtime")
	}
	return nil
}

// VerifyDetachedJournalHistory performs the same semantic replay as the
// path-based reader on an already captured physical journal. It never opens
// a file. The caller still owns the transport pin and encoding policy.
func VerifyDetachedJournalHistory(source *chronos.Ledger, replay *Runtime, checkpoint spec.GenesisCheckpoint) (*VerifiedJournalHistory, error) {
	if !source.IsDetachedJournal() {
		return nil, errors.New("kernel: expected a detached anchored journal")
	}
	if err := checkHistoryTarget(replay); err != nil {
		return nil, err
	}
	return verifyHistory(source, replay, checkpoint)
}

func verifyHistory(source *chronos.Ledger, replay *Runtime, checkpoint spec.GenesisCheckpoint) (*VerifiedJournalHistory, error) {
	verification, err := source.Verify(replay, checkpoint)
	if err != nil {
		return nil, err
	}
	if !verification.Verified() {
		return nil, fmt.Errorf("verification replay diverged: %v", verification.Divergence)
	}
	if verification.Deeds != source.DeedCount() {
		return nil, errors.New("kernel: journal replay stopped before its endpoint")
	}
	return &VerifiedJournalHistory{replay: replay, stone: source}, nil
}

func (h *VerifiedJournalHistory) World() (spec.RunID, spec.Hash) {
	if h == nil || h.replay == nil {
		return "", ""
	}
	return h.replay.Run(), h.replay.Scripture()
}

func (h *VerifiedJournalHistory) ReadHistoryPage(request HistoryPageRequest) (HistoryPage, error) {
	if h == nil || h.replay == nil {
		return HistoryPage{}, errVoidHistoryRuntime
	}
	h.replay.seal.Lock()
	defer h.replay.seal.Unlock()
	return h.replay.readHistoryPageLocked(h.stone, request)
}

func (h *VerifiedJournalHistory) PrefixAnchor(position spec.LedgerPosition) (chronos.PrefixAnchor, error) {
	if h == nil || h.replay == nil {
		return chronos.PrefixAnchor{}, errVoidHistoryRuntime
	}
	h.replay.seal.Lock()
	defer h.replay.seal.Unlock()
	if err := h.replay.refuseWatchlessWorld(); err != nil {
		return chronos.PrefixAnchor{}, err
	}
	return h.stone.PrefixAnchor(position)
}

// ReadHistoryPage returns one bounded run of this run's retained history.
//
// Every unmet condition refuses and none is skipped silently, in the order
// History asks them: the world must not have declared that nothing watches,
// and the stone must be verified — born live in this process, or marked by a
// successful verification replay. Then the exact zero cursor may begin a read,
// and every other cursor must carry both bindings: this runtime and a nonzero
// retained cursor. A cursor from another runtime refuses even when both stand
// on one ledger under one RunID; a cursor missing either half refuses as
// malformed rather than being restarted; and a cursor whose ledger is no
// longer the runtime's stone refuses because its place is gone. The storage
// door's own refusals — the limit, the span, the anchor — pass through
// unchanged.
//
// A refusal exposes no page, anchor, retained count or record, and changes
// nothing: not the cursor, the ledger, the journal, the verification fact or
// the world. The gates are the ones History already asks, and they are asked
// on every call: a page is never served from an entitlement an earlier call
// observed.
func (r *Runtime) ReadHistoryPage(request HistoryPageRequest) (HistoryPage, error) {
	if r == nil {
		return HistoryPage{}, errVoidHistoryRuntime
	}

	// The runtime lock is taken first and the stone's read lock second, the
	// order History already holds. Nothing here reaches back through a door
	// that would take either lock again.
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.readHistoryPageLocked(r.kernel.stone, request)
}

func (r *Runtime) readHistoryPageLocked(stone *chronos.Ledger, request HistoryPageRequest) (HistoryPage, error) {
	if err := r.refuseWatchlessWorld(); err != nil {
		return HistoryPage{}, err
	}
	if err := stone.RequireVerifiedHistory(); err != nil {
		return HistoryPage{}, err
	}

	// Only the exact zero cursor starts a read. Anything else is a
	// continuation, and a continuation must carry both of its bindings before
	// the storage door is asked to trust its place: stripping either half
	// would otherwise restart this runtime's read, or let it narrate a place
	// another runtime read.
	if request.Cursor != (HistoryCursor{}) {
		if request.Cursor.runtime != r {
			return HistoryPage{}, fmt.Errorf("%w: the cursor was read by another runtime",
				chronos.ErrRetainedPageCursor)
		}
		if request.Cursor.retained == (chronos.RetainedCursor{}) {
			return HistoryPage{}, fmt.Errorf("%w: the cursor carries a runtime but no retained place",
				chronos.ErrRetainedPageCursor)
		}
	}

	page, err := stone.ReadRetainedPage(chronos.RetainedPageRequest{
		After:  request.After,
		Cursor: request.Cursor.retained,
		Limit:  request.Limit,
	})
	if err != nil {
		return HistoryPage{}, err
	}

	return HistoryPage{
		Anchor: page.Anchor,
		Deeds:  page.Deeds,
		Next:   HistoryCursor{runtime: r, retained: page.Next},
		Stats:  page.Stats,
		Done:   page.Done,
	}, nil
}
