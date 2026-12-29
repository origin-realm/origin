package chronos

// The percept index is a disposable hint about where a key is not.
//
// Reading by percept key means finding the retained deeds whose Percepts map
// names one exact key. A deed's map is small and the stone is not, so a reader
// that walks the suffix one deed at a time pays the whole suffix for an answer
// that may lie in a single record. This ring is the ledger's own summary of
// which stretches of 64 retained positions could bear a key at all: for each
// stretch it keeps the fingerprints of the keys that entered it, and a
// fingerprint that is absent lets a reader walk over the stretch without
// touching one record.
//
// It is derived, capped and disposable. Nothing here is journaled, serialized
// or authoritative: the retained slice is the history, and this ring is only a
// claim about it that every reader must be able to distrust. A summary may be
// missing — never built, evicted by a rollover, or discarded after an
// inconsistent append — and every absence means exactly one thing: examine the
// records themselves. A record is returned when its own map carries the asked
// key, never because a fingerprint agreed with it. The fingerprints are not
// names; FNV-1a64 is fast and collision-prone on purpose, because a collision
// costs one examined stretch, while a false absence would cost the truth.
//
// Staleness protection is structural, not a promise that a corrupted process
// heap is recoverable. The ring is written only at the one door deeds enter
// retained memory through, under that door's own write lock, from the deed the
// door just accepted. A ring that no longer describes the count it claims, one
// whose slots do not have the shape that count requires, or a slot whose stamp
// is not the block it is asked about, is not repaired at read time and not
// rebuilt at append time: it is discarded, and the ledger continues without it.

// retainedPerceptBlockRecords is how many retained positions one summary
// covers. Blocks are positions in the retained v3 slice, unrelated to journal
// byte offsets, journal lines, world time, RunID-local ordinals or the
// canonical LedgerPosition.
const retainedPerceptBlockRecords = 64

// retainedPerceptSummaryLimit is how many summaries a production ledger keeps.
// Four thousand ninety-six summaries of forty bytes each bound the ring's
// backing capacity to 163840 bytes: a cache, never a second history.
const retainedPerceptSummaryLimit = 4096

// retainedPerceptSummaryWords is the size of one summary's membership bitmap
// in uint64 words. The low eight bits of a key's fingerprint select one of the
// 256 bits, so four words hold every bit the fingerprint can name.
const retainedPerceptSummaryWords = 4

// The frozen FNV-1a64 constants every fingerprint in this ring uses. They are
// the whole of the summary's arithmetic; a different hash would describe a
// different ring and answer nothing for keys already folded into this one.
const (
	retainedPerceptHashSeed  uint64 = 14695981039346656037
	retainedPerceptHashPrime uint64 = 1099511628211
)

// retainedPerceptSummary is one retained block's membership bitmap: the block
// ordinal it was built for, and one bit per key fingerprint that entered the
// block. A summary holds no key, no value, no record and no offset, so it can
// never be a second copy of anything the stone holds.
type retainedPerceptSummary struct {
	block uint64
	bits  [retainedPerceptSummaryWords]uint64
}

// retainedPerceptIndex is the ledger's disposable summary ring.
//
// The zero value is an unavailable ring: nothing is read from it and nothing
// is written to it. NewLedger consecrates the production ring empty — no slot
// is allocated until a deed is accepted — and a ledger raised from a journal
// builds its own ring through the same accepted restoration door.
type retainedPerceptIndex struct {
	// limit is the ring's fixed budget in blocks, 1..retainedPerceptSummaryLimit.
	// Production is retainedPerceptSummaryLimit. A smaller budget exists only
	// for tests that must drive the identical rollover arithmetic against a
	// small real ledger; it is never an exported option, never read from the
	// environment and never a mutable global.
	limit int

	// count is the retained count the summaries were built through. A ring
	// whose count is not the ledger's current retained count describes a
	// prefix the stone does not have — a ring left behind by appends it never
	// saw, or advanced past deeds it never folded — and is discarded.
	count int

	// summaries holds one summary per represented block, in block order,
	// while the ring is not yet full; afterwards slot block%limit holds the
	// newest block with that residue. Its length is always the number of
	// represented blocks capped by the limit, and its capacity never exceeds
	// the limit, so the ring's backing capacity is bounded by construction.
	summaries []retainedPerceptSummary
}

// newRetainedPerceptIndex consecrates a ring with the given private budget.
// The budget is honoured only inside 1..retainedPerceptSummaryLimit; anything
// else consecrates an unavailable ring, because a ring that cannot say how many
// blocks it may hold cannot say when a slot has been reused.
func newRetainedPerceptIndex(limit int) retainedPerceptIndex {
	if limit < 1 || limit > retainedPerceptSummaryLimit {
		return retainedPerceptIndex{}
	}
	return retainedPerceptIndex{limit: limit}
}

// disable discards the ring. It is called under the writing lock when the ring
// is found describing a prefix the ledger does not have. Nothing is rebuilt:
// the ring is optional, and the reads that follow examine records directly.
func (index *retainedPerceptIndex) disable() {
	*index = retainedPerceptIndex{}
}

// initialized reports whether this ring may be read or written at all.
func (index *retainedPerceptIndex) initialized() bool {
	return index.limit >= 1 && index.limit <= retainedPerceptSummaryLimit
}

// represented is how many summaries a retained count needs: none for an empty
// ledger, one per 64 positions after that, never more than the budget. The
// count is computed as 1+(count-1)/64 rather than (count+63)/64 so that a
// retained count near the int maximum cannot overflow into a negative
// block count.
func (index *retainedPerceptIndex) represented(count int) int {
	if count <= 0 {
		return 0
	}
	blocks := 1 + (count-1)/retainedPerceptBlockRecords
	if blocks > index.limit {
		return index.limit
	}
	return blocks
}

// coverage reports whether the ring describes the ledger's current retained
// prefix, and if so how many blocks that prefix holds and the lowest block the
// ring still vouches for.
//
// The check is constant work — a count, a slice length, a capacity — because it
// runs on every read: a reader must learn that the ring is unusable without
// paying a walk over the ring. Unusable means examine the records.
func (index *retainedPerceptIndex) coverage(count int) (blocks int, lowest int, vouched bool) {
	if !index.initialized() || index.count != count {
		return 0, 0, false
	}
	blocks = 0
	if count > 0 {
		blocks = 1 + (count-1)/retainedPerceptBlockRecords
	}
	if len(index.summaries) != index.represented(count) || cap(index.summaries) > index.limit {
		return 0, 0, false
	}
	lowest = blocks - index.limit
	if lowest < 0 {
		lowest = 0
	}
	return blocks, lowest, true
}

// summary answers whether the ring can still vouch for one block, and the
// membership bits it holds when it can.
//
// A block the ring no longer covers, or a slot whose stamp names another
// block, is a miss — and a miss is never evidence that the block holds no such
// key. It is evidence that the reader must look at the records. Both checks are
// constant work; the window test keeps an evicted block from being answered by
// the stamp a newer block with the same residue left behind.
func (index *retainedPerceptIndex) summary(block, blocks, lowest int) ([retainedPerceptSummaryWords]uint64, bool) {
	if !index.initialized() || block < lowest || block >= blocks {
		return [retainedPerceptSummaryWords]uint64{}, false
	}
	held := index.summaries[block%index.limit]
	if held.block != uint64(block) {
		return [retainedPerceptSummaryWords]uint64{}, false
	}
	return held.bits, true
}

// recordDeed folds one accepted deed into the ring.
//
// It runs at the one door into retained memory, under that door's write lock,
// after the deed has been appended: ordinal is the place the deed was given,
// and the ring's represented count, its slot count and its slot capacity must
// all be the shape that count requires. If any of them is not, the ring
// describes some other prefix — or carries backing the budget forbids, which
// would make a hint into a second history — and is discarded rather than
// advanced, because advancing it would let its fingerprints vouch for
// positions it never saw.
//
// Every failure here is silent by design. The deed has already been accepted by
// the stone and is already in memory; a derived hint may never turn a
// successful append into a returned error, and the ring is optional. A partial
// block may be completed only from its own summary: this deed alone cannot say
// what its predecessors contributed, and rebuilding the block from the newest
// record would omit every earlier key and hide matches.
func (index *retainedPerceptIndex) recordDeed(ordinal int, deed AionDecree) {
	if !index.initialized() {
		return
	}
	if index.count != ordinal || len(index.summaries) != index.represented(ordinal) ||
		cap(index.summaries) > index.limit {
		index.disable()
		return
	}

	block := ordinal / retainedPerceptBlockRecords
	slot := block % index.limit
	if ordinal%retainedPerceptBlockRecords == 0 {
		if block < index.limit {
			// A block the ring has never held: grow by a geometric step,
			// clamped to the budget so the backing capacity bound holds.
			if len(index.summaries) == cap(index.summaries) {
				grown := len(index.summaries) * 2
				if grown < 1 {
					grown = 1
				}
				if grown > index.limit {
					grown = index.limit
				}
				slots := make([]retainedPerceptSummary, len(index.summaries), grown)
				copy(slots, index.summaries)
				index.summaries = slots
			}
			index.summaries = append(index.summaries, retainedPerceptSummary{block: uint64(block)})
		} else {
			// The budget is spent: this block claims the slot its residue
			// names, and the stamp it replaces is the eviction. Only the
			// summary is dropped — the positions it described stay retained
			// and readable, and a read of them examines records directly.
			index.summaries[slot] = retainedPerceptSummary{block: uint64(block)}
		}
	} else if index.summaries[slot].block != uint64(block) {
		index.disable()
		return
	}

	summary := &index.summaries[slot]
	for key := range deed.Percepts {
		word, mask := retainedPerceptBit(key)
		summary.bits[word] |= mask
	}
	index.count = ordinal + 1
}

// retainedPerceptBit names the membership bit one exact key selects: the low
// eight bits of its FNV-1a64 fingerprint, over the key's own bytes, with no
// intermediate copy of the string. The fingerprint decides which stretches a
// reader may skip; it never decides which records are returned.
func retainedPerceptBit(key string) (word int, mask uint64) {
	fingerprint := retainedPerceptHashSeed
	for position := range len(key) {
		fingerprint ^= uint64(key[position])
		fingerprint *= retainedPerceptHashPrime
	}
	bit := fingerprint & 0xff
	return int(bit >> 6), uint64(1) << (bit & 63)
}
