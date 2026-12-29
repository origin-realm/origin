package chronos

// A retained read is a bounded walk of the stone's own memory.
//
// Deeds answers every carved deed at once: it allocates for the whole retained
// count and renders every record, which is what a caller wanting the whole
// history asks for and exactly what a caller wanting the first few deeds of a
// very long history must not pay. This file adds the other door: one
// contiguous run of retained records, the anchor that names where the run
// starts, and a cursor that remembers where the next run begins.
//
// What is bounded is records, not bytes. One page visits and copies exactly
// the records it returns, plus at most one explicitly requested anchor, so a
// stone bearing a hundred thousand deeds costs no more than a stone bearing
// ten. It is not a byte budget, a search bound, an authorization decision or a
// promise about wall time: a single lawful deed may be enormous, and the copy
// of a returned record is as large as that record. What a page must never do
// is touch records it does not return — a full-history scan wearing a page's
// clothes would make the bound a lie while every counter still read one.
//
// This is structural storage inspection, exactly as Deeds is. It reads an
// unverified raised stone and confers no verified authority: the runtime fact
// that entitles a reader to speak of retained bytes as a world's history is
// asked by the doors that narrate history, not here.

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// MaximumRetainedPageRecords is the largest page one request may ask for. A
// page exists so that reading a history costs the size of a page and not the
// size of the history; a limit large enough to seat the whole stone would put
// the cost back and keep the name. A caller that wants every record walks the
// cursor instead, or asks Deeds for the whole history outright.
const MaximumRetainedPageRecords = 256

// Errors a retained read raises.
var (
	// ErrRetainedPageLimit refuses a page whose limit is not 1..256. A limit
	// of zero is not "unlimited" — a bound the caller forgot to give is the
	// one request that must not silently mean "read everything".
	ErrRetainedPageLimit = errors.New("chronos: a retained page asks for a record count outside 1..256")

	// ErrRetainedPageCursor refuses a cursor that is not this stone's, that
	// carries a frozen span this stone cannot bear, or that is handed
	// alongside an anchor a continuation may not read. The caller is told
	// rather than quietly restarted at a place it did not ask for.
	ErrRetainedPageCursor = errors.New("chronos: the retained cursor does not belong to this stone's read")

	// ErrRetainedPageAnchor refuses an anchor no retained record bears. The
	// lookup is by event id through the stone's own index; a name the stone
	// never carved is answered with that absence, never with the nearest
	// place.
	ErrRetainedPageAnchor = errors.New("chronos: no retained record bears the named anchor")
)

// errVoidRetainedStone answers a call on no stone at all. It is an input
// error like the rest — a nil ledger is the caller's mistake to correct, not
// a condition to panic over.
var errVoidRetainedStone = errors.New("chronos: a void stone keeps no retained page")

// RetainedCursor names a place in the retained v3 slice and the read that
// place belongs to.
//
// The ledger binding is what makes a cursor an identity rather than a number:
// two stones can bear the same event ids and the same count, and a cursor that
// remembered only a number would continue on either. The next and through
// fields are zero-based indexes into the retained slice, never journal byte
// offsets, journal line numbers, RunID-local ordinals, world time or a new
// canonical LedgerPosition.
//
// A cursor is an immutable process-local value. It carries no serialized or
// durable resume promise, points at no returned slice and keeps no copy of
// history: copying one is copying three words, and reusing one returns the
// same slice of the same fixed retained prefix.
//
// Only the exact zero value begins a read. Every other value — including one
// whose fields are half set — is a continuation, and it is refused unless the
// ledger binding is this stone, so a cursor can never quietly lose its place.
type RetainedCursor struct {
	ledger  *Ledger
	next    int
	through int
}

// RetainedPageRequest asks for one bounded run of retained records.
//
// A zero cursor begins a new read: the stone captures its own current end
// under the read lock, and After — when given — names the anchor that closed
// the previous page. A nonzero cursor continues the read it belongs to, and
// then After must be empty: a continuation that also named an anchor would be
// two answers about where to start.
type RetainedPageRequest struct {
	After  spec.EventID
	Cursor RetainedCursor
	Limit  int
}

// RetainedPageStats counts what one page did. These are traversal and copy
// counts, not claims about bytes, wall time, authorization or search: they
// say how many retained records the page visited for output and how many it
// copied, which is what makes a bounded page observable at all.
type RetainedPageStats struct {
	// From is the index of the first candidate record of this page, and
	// Through is the exclusive retained end this read captured — or, on a
	// continuation, the end its cursor froze. A later append moves neither.
	From    int
	Through int

	// Scanned is the number of adjacent retained records visited for output,
	// and Copied is the number of records this page rendered as owned
	// copies: the scanned records, plus the anchor when one was requested.
	Scanned int
	Copied  int
}

// RetainedPage is one bounded answer over the retained v3 slice.
type RetainedPage struct {
	// Anchor is the owned copy of the record named by After, when one was
	// requested and found. It is not one of the returned deeds.
	Anchor *AionDecree

	// Deeds are owned copies of the adjacent records this page returns, in
	// the order inscribed. Mutating any of them changes nothing carved and
	// nothing a later page returns.
	Deeds []AionDecree

	// Next continues this read. It is always bound — to this stone, to the
	// end this read captured — including at Done, so a terminal cursor
	// remains a terminal cursor and never silently restarts after append.
	Next RetainedCursor

	// Stats counts what this page visited and copied.
	Stats RetainedPageStats

	// Done reports that the page reached the end this read captured.
	Done bool
}

// ReadRetainedPage returns one bounded run of the retained v3 records.
//
// Every unmet condition refuses and none is skipped silently: the limit must
// lie in 1..MaximumRetainedPageRecords; only the exact zero cursor begins a
// read, and any other cursor must carry this stone's binding and span a region
// this stone bears; a continuation must bring no anchor; and a named anchor
// must stand in the retained slice. A refusal returns the zero page and
// changes nothing — not the cursor, the ledger, the journal, the verification
// fact or the world.
func (l *Ledger) ReadRetainedPage(request RetainedPageRequest) (RetainedPage, error) {
	if l == nil {
		return RetainedPage{}, errVoidRetainedStone
	}
	if request.Limit < 1 || request.Limit > MaximumRetainedPageRecords {
		return RetainedPage{}, fmt.Errorf("%w: %d", ErrRetainedPageLimit, request.Limit)
	}

	// One read lock covers the whole page: the captured end, the anchor
	// lookup and copy, and the copies of the returned records. A reader that
	// released the lock between them would capture an end it no longer holds
	// still, and the cursor would name a span that never existed at once.
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.readRetainedPageLocked(request)
}

// readRetainedPageLocked resolves one request against the held retained slice.
func (l *Ledger) readRetainedPageLocked(request RetainedPageRequest) (RetainedPage, error) {
	cursor := request.Cursor

	// Only the exact zero value begins a read. Every other value is a
	// continuation, and it must carry this stone's binding before anything
	// about it is believed: a place with no stone is not a fresh read and not
	// this stone's continuation either, and discarding its place would be the
	// silent restart this door exists to refuse.
	if cursor == (RetainedCursor{}) {
		// The end is captured here, under this read's own lock: append after
		// it is excluded from this whole chain.
		cursor = RetainedCursor{ledger: l, through: len(l.deeds)}
		if request.After == "" {
			return l.pageFromLocked(cursor, nil, request.Limit), nil
		}
		anchorIndex, carved := l.deedIndex[request.After]
		if !carved {
			return RetainedPage{}, fmt.Errorf("%w: %s", ErrRetainedPageAnchor, request.After)
		}
		// The anchor is exclusive: it names where the page begins, and it is
		// not one of the records the page returns.
		anchor := echoOfAionDecree(l.deeds[anchorIndex])
		cursor.next = anchorIndex + 1
		return l.pageFromLocked(cursor, &anchor, request.Limit), nil
	}

	// A continuation continues only on the stone that gave it. A cursor is
	// never rebound, never restarted and never recalculated: another stone's
	// cursor — or a place with no stone at all — is a refusal, not an
	// invitation to begin again at zero.
	if cursor.ledger == nil {
		return RetainedPage{}, fmt.Errorf("%w: the cursor carries a place but no stone",
			ErrRetainedPageCursor)
	}
	if cursor.ledger != l {
		return RetainedPage{}, fmt.Errorf("%w: the cursor was read from another stone",
			ErrRetainedPageCursor)
	}
	if request.After != "" {
		return RetainedPage{}, fmt.Errorf("%w: a continuation reads no anchor, but After names %s",
			ErrRetainedPageCursor, request.After)
	}
	// The frozen span must be one this stone can bear. The end may trail the
	// stone — append since the capture is expected — but it may not exceed it,
	// and the place must lie between the start of the slice and that end.
	if cursor.next < 0 || cursor.next > cursor.through || cursor.through > len(l.deeds) {
		return RetainedPage{}, fmt.Errorf("%w: the cursor spans %d..%d of a stone bearing %d records",
			ErrRetainedPageCursor, cursor.next, cursor.through, len(l.deeds))
	}
	return l.pageFromLocked(cursor, nil, request.Limit), nil
}

// pageFromLocked copies one run of records out of the held slice.
//
// The page allocates for the records it returns — never for the retained
// count — and reads only l.deeds[next:next+k]. Everything else on the stone is
// left untouched, which is the whole claim of this API.
func (l *Ledger) pageFromLocked(cursor RetainedCursor, anchor *AionDecree, limit int) RetainedPage {
	// Remaining is taken before k is chosen so the request arithmetic cannot
	// wrap: k never exceeds the span the cursor froze.
	remaining := cursor.through - cursor.next
	k := remaining
	if limit < k {
		k = limit
	}

	deeds := make([]AionDecree, 0, k)
	for index := cursor.next; index < cursor.next+k; index++ {
		deeds = append(deeds, echoOfAionDecree(l.deeds[index]))
	}

	copied := k
	if anchor != nil {
		copied++
	}
	next := RetainedCursor{ledger: cursor.ledger, next: cursor.next + k, through: cursor.through}

	return RetainedPage{
		Anchor: anchor,
		Deeds:  deeds,
		Next:   next,
		Stats: RetainedPageStats{
			From:    cursor.next,
			Through: cursor.through,
			Scanned: k,
			Copied:  copied,
		},
		Done: next.next == cursor.through,
	}
}
