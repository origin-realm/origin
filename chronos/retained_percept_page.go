package chronos

// A percept page is the keyed sibling of the contiguous retained page: the same
// bounds, the same ledger binding, the same exclusive anchor and the same
// frozen end — but it returns only the records whose own Percepts map carries
// one exact key, and it consults the ledger's disposable block summaries to
// walk over stretches that cannot carry that key at all.
//
// What is bounded here is still records, not bytes: a page copies the records
// it returns plus at most one explicitly requested anchor, and a skipped
// stretch touches no record, no value and no key. The summary may say no or say
// nothing; it may never say that a stretch holds a key when no record does. So
// a returned record is always the one whose own map carries the exact key, and
// a fingerprint that merely agrees with it is never a reason to return
// anything. Membership is exact Go string byte identity: the empty string is a
// key like any other rather than a wildcard, a present key with a nil, false or
// empty value is present, and a deed bearing several keys appears once per
// query that names one of them.
//
// This is structural storage inspection, exactly as ReadRetainedPage is. It
// reads an unverified raised stone and confers no verified authority; the
// runtime that would narrate these records as a world's history asks that
// question at its own door, in kernel, before this one is reached.

import (
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// RetainedPerceptCursor names a place in the retained v3 slice, the read that
// place belongs to, and the exact key that read is seeking.
//
// The key is part of the identity, not a parameter a continuation may change: a
// cursor that remembered only its place would let a caller continue one query
// under another predicate and mistake the second answer for the first. The
// inner cursor carries the ledger binding and the frozen span, and is the only
// thing here that names where the read stands.
//
// A cursor is an immutable process-local value with no serialized or durable
// resume promise. Only the exact zero value begins a read; every other value is
// a continuation, and a continuation missing either half — a place without a
// stone, or a key with no place — is refused rather than restarted.
type RetainedPerceptCursor struct {
	retained RetainedCursor
	key      string
}

// RetainedPerceptPageRequest asks for one bounded run of retained records that
// all carry one exact map key.
//
// A zero cursor begins a new read: the stone captures its own current end under
// the read lock, and After — when given — names the anchor that closed the
// previous page. A nonzero cursor continues the read it belongs to, and then
// After must be empty and the Key must be the same exact key: a continuation
// that named either differently would be a second answer about what was asked.
type RetainedPerceptPageRequest struct {
	Key    string
	After  spec.EventID
	Cursor RetainedPerceptCursor
	Limit  int
}

// RetainedPerceptPageStats counts what one page did.
//
// These are traversal and copy counts, not claims about bytes, wall time,
// authorization or search. Scanned counts retained records actually examined
// for exact membership; Skipped counts retained positions bypassed because a
// summary proved the key could not stand in that stretch; BlocksTested counts
// the summary membership tests this call actually made, once per reached block
// segment; Copied counts the records returned, plus the anchor when one was
// requested. The three are kept apart so that a walk over a block can never be
// disguised as a visit to its records: every page satisfies
// next-From == Scanned+Skipped.
type RetainedPerceptPageStats struct {
	// From is the index of the first candidate position of this page, and
	// Through is the exclusive retained end this read captured — or, on a
	// continuation, the end its cursor froze. A later append moves neither.
	From    int
	Through int

	Scanned      int
	Skipped      int
	Copied       int
	BlocksTested int
}

// RetainedPerceptPage is one bounded answer over the retained v3 slice,
// selected by one exact percept key.
type RetainedPerceptPage struct {
	// Anchor is the owned copy of the record named by After, when one was
	// requested and found. It need not carry the requested key and need not
	// belong to any particular run; it is not one of the returned deeds.
	Anchor *AionDecree

	// Deeds are owned copies of the selected retained records, in the order
	// inscribed. Mutating any of them changes nothing carved and nothing a
	// later page returns.
	Deeds []AionDecree

	// Next continues this read. It is always bound — to this stone, to the
	// end this read captured and to the key it seeks — including at Done, so
	// a terminal cursor remains terminal and never silently restarts after
	// append.
	Next RetainedPerceptCursor

	// Stats counts what this page visited, skipped and copied.
	Stats RetainedPerceptPageStats

	// Done reports that the page reached the end this read captured. A full
	// page may be Done, and an empty page may not be: Done speaks of the
	// frozen end, never of whether more matches lie ahead.
	Done bool
}

// LatestVerifiedPerceptDeed returns an owned copy of the last verified-history
// record carrying key. Selection is by map membership in inscription order,
// not by run or by the identity inside a delivery. Unavailable history and a
// missing key both return no record.
func (l *Ledger) LatestVerifiedPerceptDeed(key string) (AionDecree, bool) {
	if l == nil {
		return AionDecree{}, false
	}
	l.seal.RLock()
	defer l.seal.RUnlock()
	if l.requireVerifiedHistoryLocked() != nil {
		return AionDecree{}, false
	}

	// Most recipients are near the tail. Search a block's worth of records
	// before consulting the optional summaries, under the same read lock.
	end := len(l.deeds)
	near := max(0, end-retainedPerceptBlockRecords)
	if deed, found := lastPerceptDeed(l.deeds[near:], key); found || near == 0 {
		return deed, found
	}
	blocks, lowest, usable := l.perceptIndex.coverage(end)
	end = near
	if usable {
		word, mask := retainedPerceptBit(key)
		for end > lowest*retainedPerceptBlockRecords {
			block := (end - 1) / retainedPerceptBlockRecords
			start := block * retainedPerceptBlockRecords
			// Only a vouched negative can skip a block. A positive bit may
			// be a collision or may belong to the part already searched.
			bits, held := l.perceptIndex.summary(block, blocks, lowest)
			if !held || bits[word]&mask != 0 {
				if deed, found := lastPerceptDeed(l.deeds[start:end], key); found {
					return deed, true
				}
			}
			end = start
		}
	}
	// No index, or the remaining prefix is older than the ring.
	return lastPerceptDeed(l.deeds[:end], key)
}

func lastPerceptDeed(deeds []AionDecree, key string) (AionDecree, bool) {
	for i := len(deeds) - 1; i >= 0; i-- {
		if _, present := deeds[i].Percepts[key]; present {
			return echoOfAionDecree(deeds[i]), true
		}
	}
	return AionDecree{}, false
}

// ReadRetainedPerceptPage returns one bounded run of the retained v3 records
// whose Percepts map carries one exact key.
//
// Every unmet condition refuses and none is skipped silently, in the same order
// the contiguous page asks them: the limit must lie in 1..256; only the exact
// zero cursor begins a read, and any other cursor must carry this stone's
// binding and the same key and span a region this stone bears; a continuation
// must bring no anchor; and a named anchor must stand in the retained slice. A
// refusal returns the zero page and changes nothing — not the cursor, the
// ledger, the ring, the journal, the verification fact or the world.
//
// The returned records are the ones whose own map carries the key. An
// unavailable, stale or evicted summary only makes the page examine more
// records; it never changes which records the page returns.
func (l *Ledger) ReadRetainedPerceptPage(request RetainedPerceptPageRequest) (RetainedPerceptPage, error) {
	if l == nil {
		return RetainedPerceptPage{}, errVoidRetainedStone
	}
	if request.Limit < 1 || request.Limit > MaximumRetainedPageRecords {
		return RetainedPerceptPage{}, fmt.Errorf("%w: %d", ErrRetainedPageLimit, request.Limit)
	}

	// One read lock covers the whole page: the captured end, the ring's
	// eligibility, the anchor lookup and copy, the exact examinations and the
	// copies of the returned records. A reader that released the lock between
	// them would capture an end it no longer holds still, and would read a
	// summary beside records it no longer describes.
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.readRetainedPerceptPageLocked(request)
}

// readRetainedPerceptPageLocked resolves one request against the held retained
// slice.
func (l *Ledger) readRetainedPerceptPageLocked(request RetainedPerceptPageRequest) (RetainedPerceptPage, error) {
	cursor := request.Cursor

	// Only the exact zero value begins a read. Every other value is a
	// continuation and must carry this stone's binding and its own key before
	// anything about it is believed: a key with no place is not a fresh read
	// and not this stone's continuation either, and discarding its place would
	// be the silent restart this door exists to refuse.
	if cursor == (RetainedPerceptCursor{}) {
		// The end is captured here, under this read's own lock: append after
		// it is excluded from this whole chain.
		cursor = RetainedPerceptCursor{
			retained: RetainedCursor{ledger: l, through: len(l.deeds)},
			key:      request.Key,
		}
		if request.After == "" {
			return l.scanRetainedPerceptPageLocked(cursor, nil, request.Limit), nil
		}
		anchorIndex, carved := l.deedIndex[request.After]
		if !carved {
			return RetainedPerceptPage{}, fmt.Errorf("%w: %s", ErrRetainedPageAnchor, request.After)
		}
		// The anchor is exclusive: it names where the page begins, and it is
		// not one of the records the page returns. It need not carry the
		// requested key — an anchor is a place, not a predicate.
		anchor := echoOfAionDecree(l.deeds[anchorIndex])
		cursor.retained.next = anchorIndex + 1
		return l.scanRetainedPerceptPageLocked(cursor, &anchor, request.Limit), nil
	}

	// A continuation continues only on the stone that gave it, under the key
	// that was asked. A cursor is never rebound, never restarted and never
	// re-keyed: another stone's cursor, a key with no place, or a place the
	// stone cannot bear is a refusal, not an invitation to begin again.
	if cursor.retained.ledger == nil {
		return RetainedPerceptPage{}, fmt.Errorf("%w: the cursor carries a key but no stone",
			ErrRetainedPageCursor)
	}
	if cursor.retained.ledger != l {
		return RetainedPerceptPage{}, fmt.Errorf("%w: the cursor was read from another stone",
			ErrRetainedPageCursor)
	}
	if request.After != "" {
		return RetainedPerceptPage{}, fmt.Errorf("%w: a continuation reads no anchor, but After names %s",
			ErrRetainedPageCursor, request.After)
	}
	if cursor.key != request.Key {
		return RetainedPerceptPage{}, fmt.Errorf("%w: the cursor seeks the key %q, not %q",
			ErrRetainedPageCursor, cursor.key, request.Key)
	}
	// The frozen span must be one this stone can bear. The end may trail the
	// stone — append since the capture is expected — but it may not exceed it,
	// and the place must lie between the start of the slice and that end.
	if cursor.retained.next < 0 || cursor.retained.next > cursor.retained.through ||
		cursor.retained.through > len(l.deeds) {
		return RetainedPerceptPage{}, fmt.Errorf("%w: the cursor spans %d..%d of a stone bearing %d records",
			ErrRetainedPageCursor, cursor.retained.next, cursor.retained.through, len(l.deeds))
	}
	return l.scanRetainedPerceptPageLocked(cursor, nil, request.Limit), nil
}

// scanRetainedPerceptPageLocked walks the held slice for one exact key.
//
// The walk is over blocks of 64 retained positions. When the ring vouches for a
// block and its summary lacks the key's bit, the whole remaining span of that
// block is skipped without touching a record — clamped to the frozen end and
// computed from the positions still owed, never from unchecked block
// arithmetic. Every other span is examined position by position, and a position
// is returned only when its own Percepts map carries the exact key.
//
// The eligibility of the ring is decided once against the current retained
// count rather than the frozen end: an append into the final shared block can
// only add bits to a summary — turning a skip into an examination, never the
// reverse — and an append that opens a new block can only evict a summary,
// which sends the reader back to the records. Neither can hide a match.
func (l *Ledger) scanRetainedPerceptPageLocked(cursor RetainedPerceptCursor, anchor *AionDecree, limit int) RetainedPerceptPage {
	inner := cursor.retained
	from, through := inner.next, inner.through
	word, mask := retainedPerceptBit(cursor.key)
	blocks, lowest, vouched := l.perceptIndex.coverage(len(l.deeds))

	// The page allocates for the bound the caller gave — never for the
	// retained count — and returns an owned empty slice when nothing matches.
	deeds := make([]AionDecree, 0, limit)
	scanned, skipped, tested := 0, 0, 0

	next := from
walk:
	for next < through {
		block := next / retainedPerceptBlockRecords
		// The span this block still owes this read: to the block's end, or to
		// the frozen end when that comes first. remaining is taken before the
		// clamp so the subtraction cannot wrap.
		span := retainedPerceptBlockRecords - next%retainedPerceptBlockRecords
		if remaining := through - next; span > remaining {
			span = remaining
		}
		if vouched {
			if bits, held := l.perceptIndex.summary(block, blocks, lowest); held {
				tested++
				if bits[word]&mask == 0 {
					// No key folded into this block selects this bit, so no
					// record of the span can carry the exact key. The span is
					// walked over, not through: nothing here is read, decoded
					// or copied.
					skipped += span
					next += span
					continue
				}
			}
		}
		for position := next; position < next+span; position++ {
			scanned++
			if _, present := l.deeds[position].Percepts[cursor.key]; !present {
				continue
			}
			deeds = append(deeds, echoOfAionDecree(l.deeds[position]))
			if len(deeds) == limit {
				// The bound is reached: the walk stops at the last examined
				// position and a later continuation resumes there. Whether
				// more matches lie ahead is not asked here.
				next = position + 1
				break walk
			}
		}
		next += span
	}

	copied := len(deeds)
	if anchor != nil {
		copied++
	}
	return RetainedPerceptPage{
		Anchor: anchor,
		Deeds:  deeds,
		Next: RetainedPerceptCursor{
			retained: RetainedCursor{ledger: inner.ledger, next: next, through: through},
			key:      cursor.key,
		},
		Stats: RetainedPerceptPageStats{
			From:         from,
			Through:      through,
			Scanned:      scanned,
			Skipped:      skipped,
			Copied:       copied,
			BlocksTested: tested,
		},
		Done: next == through,
	}
}
