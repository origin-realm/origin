package resident

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// One page is bounded by count and by the canonical bytes of the deliveries it
// carries. Both bounds are fixed rather than caller-raised: this door exists so
// one recipient consumer can catch up between steps, not so a host can export a
// world's history through a resident read.
const (
	maxDeliveryPageCount = 256
	maxDeliveryPageBytes = 1 << 20

	// deliveryPageChunk caps how many retained records one underlying read
	// copies. The cap bounds a chunk's records, not its bytes: one lawful
	// deed may be enormous, and the page budget that bounds the answer does
	// not bound the read.
	deliveryPageChunk = 32
)

// DeliveryCursor is one caller's resume point in a recipient's delivery
// backlog: the world whose recorded deliveries were read, and the last
// delivery the caller accepted from it. Use JournalDeliveryCursor for
// serialized continuation against physical journal evidence.
//
// An empty cursor starts before the first delivery addressed to that
// recipient. A nonempty cursor must bind this run, this scripture, and this
// recipient, and must name a delivery the world already recorded to that
// recipient; anything else refuses rather than being reinterpreted, because a
// cursor that could be healed into another world's line would read another
// resident's mail.
type DeliveryCursor struct {
	RunID           spec.RunID   `json:"run_id"`
	Scripture       spec.Hash    `json:"scripture"`
	SelfID          spec.SelfID  `json:"self_id"`
	DeliveryEventID spec.EventID `json:"delivery_event_id"`
}

// empty answers whether this cursor starts before the first recorded delivery.
func (cursor DeliveryCursor) empty() bool {
	return cursor.RunID == "" && cursor.Scripture == "" && cursor.SelfID == "" && cursor.DeliveryEventID == ""
}

// DeliveryPage is one owned, bounded slice of the deliveries a world already
// addressed to one recipient, in canonical history order.
type DeliveryPage struct {
	// Deliveries holds the returned deliveries in the order the stone
	// records them. Every delivery is an owned copy: its observation bytes,
	// source events, and memory receipt share no memory with the runtime.
	Deliveries []genesis.ObservationDelivery `json:"deliveries"`

	// Next is the cursor that continues after the last returned delivery. It
	// is the caller's own cursor when this page returned nothing — the end of
	// history is not an error and not a move.
	Next DeliveryCursor `json:"next"`
}

// ReadDeliveries returns one bounded, owned page of the observation deliveries
// this world already addressed to one recipient, in canonical history order,
// with the cursor that continues after the last returned delivery.
//
// The caller is a trusted Host reader, exactly as DeliveryAt is: naming a
// resident is not authentication, and this door grants no standing, mailbox,
// or policy exemption the world did not already record for that SelfID. The
// call walks the runtime's own retained history in chunks of at most 32
// records, so it holds one chunk and at most one anchor rather than a
// whole-history snapshot. Its first successful read fixes the exclusive
// retained end the whole call walks, and every continuation rechecks the
// runtime's authority — reading history, not storage. Every candidate
// delivery is decoded through deliveryFromDeed, including memory-receipt
// correspondence, and only the values, incarnation, and epoch already
// recorded for that recipient are answered. Hosts keep their existing duty to
// serialize world effects; this is not a subscription, an acknowledgment, or
// a consumer.
//
// An empty cursor starts before the first delivery. A nonempty cursor must
// bind this run, this scripture, and this recipient, and must name a delivery
// already recorded to that recipient: an unknown, foreign, or unaddressed
// cursor refuses, and no cursor is ever healed or restarted silently.
//
// Count and canonical byte budget both bound the returned data. Bytes are
// counted as the lengths of each returned delivery's canonical rendering,
// excluding this envelope and its cursor. A first delivery that cannot fit
// refuses the call — an error, no page, and a zero cursor — while the
// caller's own cursor still stands at its own value outside the returned
// page; a delivery after one that fit stops the page, so the cursor advances
// only over deliveries actually returned and nothing is ever skipped. The
// delivery that did not fit is offered again by the next call. The end of
// history answers an empty list and the unchanged cursor, and a later
// appended delivery continues from it, because every call begins a fresh read
// at its own cursor. A world that refuses to be read — no gaze, unverified
// history — refuses here with its own error and no page: this door no longer
// answers a refusal as an empty page.
//
// A canceled call or a delivery that fails validation returns an error and no
// page, never a partial one that would let a consumer believe it had caught
// up. Nothing here writes: no receipt, no acknowledgment, no provider, no
// file. Bounding each read bounds no total: an absent recipient's whole
// retained suffix is still copied chunk by chunk, and no entry of the durable
// cursor — which advances only on a returned delivery — changes that.
func ReadDeliveries(
	ctx context.Context,
	runtime *kernel.Runtime,
	self spec.SelfID,
	cursor DeliveryCursor,
	limit int,
	maxBytes int,
) (DeliveryPage, error) {
	if runtime == nil {
		return DeliveryPage{}, fmt.Errorf("%w: a delivery page needs a context, a runtime, and a recipient", ErrInvalidRequest)
	}
	if err := validateDeliveryPageRequest(ctx, self, limit, maxBytes); err != nil {
		return DeliveryPage{}, err
	}
	run, scripture := runtime.Run(), runtime.Scripture()
	if !cursor.empty() {
		if err := bindDeliveryCursor(cursor, run, scripture, self); err != nil {
			return DeliveryPage{}, err
		}
	}
	return readDeliveryPage(ctx, runtime.ReadHistoryPage, self, cursor, limit, maxBytes, run, scripture)
}

func validateDeliveryPageRequest(ctx context.Context, self spec.SelfID, limit, maxBytes int) error {
	if ctx == nil || self == "" {
		return fmt.Errorf("%w: a delivery page needs a context, a runtime, and a recipient", ErrInvalidRequest)
	}
	if limit < 1 || limit > maxDeliveryPageCount {
		return fmt.Errorf("%w: page limit %d is outside 1..%d", ErrInvalidRequest, limit, maxDeliveryPageCount)
	}
	if maxBytes < 1 || maxBytes > maxDeliveryPageBytes {
		return fmt.Errorf("%w: page byte budget %d is outside 1..%d", ErrInvalidRequest, maxBytes, maxDeliveryPageBytes)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("resident: read deliveries: %w", err)
	}
	return nil
}

// readDeliveryPage walks the runtime's own bounded retained read and returns
// the deliveries it holds for one recipient. The walk belongs to one public
// call: the delivery cursor locates a record in the recipient's line and
// the opaque retained cursor only continues this call's read. The caller
// supplies the history reader for the same source throughout the traversal.
//
// Every unmet condition refuses, and every refusal is the whole call's: a
// later read that fails after valid deliveries discards them rather than
// answering a partial page.
func readDeliveryPage(
	ctx context.Context,
	read func(kernel.HistoryPageRequest) (kernel.HistoryPage, error),
	self spec.SelfID,
	cursor DeliveryCursor,
	limit int,
	maxBytes int,
	run spec.RunID,
	scripture spec.Hash,
) (DeliveryPage, error) {
	return readBoundDeliveryPage(ctx, read, self, cursor, limit, maxBytes, run, scripture, nil)
}

type deliveryPageProof struct {
	match func(chronos.AionDecree) error
	last  *chronos.AionDecree
}

func readBoundDeliveryPage(
	ctx context.Context,
	read func(kernel.HistoryPageRequest) (kernel.HistoryPage, error),
	self spec.SelfID,
	cursor DeliveryCursor,
	limit int,
	maxBytes int,
	run spec.RunID,
	scripture spec.Hash,
	proof *deliveryPageProof,
) (DeliveryPage, error) {
	page := DeliveryPage{Deliveries: make([]genesis.ObservationDelivery, 0), Next: cursor}
	used := 0
	// A fresh call anchors its first read on the caller's own cursor — the
	// stone's indexed lookup, never a scan of the prefix — and continues from
	// the opaque cursor each read returned. A fresh read is asked for at most
	// the slots still wanting deliveries, so a full page can never hide an
	// unread candidate: one deed yields at most one delivery.
	request := kernel.HistoryPageRequest{After: cursor.DeliveryEventID, Limit: deliveryChunkLimit(limit)}
	for {
		if err := ctx.Err(); err != nil {
			return DeliveryPage{}, fmt.Errorf("resident: read deliveries: %w", err)
		}
		chunk, err := read(request)
		if err != nil {
			// A fresh anchored read is the one read that may answer that its
			// anchor is not carved. That is the caller's cursor naming nothing
			// this world recorded, not a failed read. A continuation reads no
			// anchor, so the same word from one is a read failure and is
			// carried as itself.
			if request.After != "" && errors.Is(err, chronos.ErrRetainedPageAnchor) {
				return DeliveryPage{}, fmt.Errorf("%w: cursor delivery event %s is not in this history: %w",
					ErrNoPercept, request.After, err)
			}
			return DeliveryPage{}, fmt.Errorf("resident: read deliveries: %w", err)
		}
		// The answer is read only after its error was judged, and never in
		// part: an impossible page is a refusal, not a shape to repair.
		if request.After != "" {
			if chunk.Anchor == nil || chunk.Anchor.Event.EventID != request.After {
				return DeliveryPage{}, fmt.Errorf("%w: the anchored read returned no record for %s",
					ErrConflict, request.After)
			}
			if err := validateDeliveryAnchor(*chunk.Anchor, self, run, scripture); err != nil {
				return DeliveryPage{}, err
			}
			if proof != nil && proof.match != nil {
				if err := proof.match(*chunk.Anchor); err != nil {
					return DeliveryPage{}, err
				}
			}
		} else if chunk.Anchor != nil {
			return DeliveryPage{}, fmt.Errorf("%w: an unanchored read returned anchor %s",
				ErrConflict, chunk.Anchor.Event.EventID)
		}
		if chunk.Next == (kernel.HistoryCursor{}) {
			return DeliveryPage{}, fmt.Errorf("%w: a successful read returned no cursor to continue", ErrConflict)
		}
		if len(chunk.Deeds) == 0 && !chunk.Done {
			return DeliveryPage{}, fmt.Errorf("%w: a read returned no records without reaching its end", ErrConflict)
		}
		stopped := false
		for index := range chunk.Deeds {
			if err := ctx.Err(); err != nil {
				return DeliveryPage{}, fmt.Errorf("resident: read deliveries: %w", err)
			}
			deed := chunk.Deeds[index]
			if deed.Event.RunID != run {
				// A shared stone carries every run that wrote on it. Another
				// run's deeds are not this world's deliveries, so they neither
				// enter a page nor block one — and they are never decoded.
				continue
			}
			value, present := deed.Percepts[string(self)]
			if !present {
				continue
			}
			delivery, err := deliveryFromDeed(deed, value, run, scripture)
			if err != nil {
				return DeliveryPage{}, err
			}
			if delivery.Percept.SelfID != self {
				return DeliveryPage{}, fmt.Errorf("%w: delivery %s belongs to %s, not %s",
					ErrConflict, delivery.Percept.DeliveryEventID, delivery.Percept.SelfID, self)
			}
			size, err := canonicalDeliveryLength(delivery)
			if err != nil {
				return DeliveryPage{}, err
			}
			if used+size > maxBytes {
				if len(page.Deliveries) == 0 {
					return DeliveryPage{}, fmt.Errorf("%w: next delivery %s is %d canonical bytes, above the %d-byte page budget",
						ErrInvalidRequest, delivery.Percept.DeliveryEventID, size, maxBytes)
				}
				// The remaining budget is spent. Stop before the delivery that
				// does not fit, leaving the cursor on the last delivery actually
				// returned so the next call resumes there instead of skipping
				// it — and stop without decoding the records this read already
				// copied behind it.
				stopped = true
				break
			}
			page.Deliveries = append(page.Deliveries, delivery)
			used += size
			page.Next = DeliveryCursor{RunID: run, Scripture: scripture, SelfID: self, DeliveryEventID: delivery.Percept.DeliveryEventID}
			if proof != nil {
				proof.last = &chunk.Deeds[index]
			}
		}
		if stopped || len(page.Deliveries) >= limit || chunk.Done {
			break
		}
		request = kernel.HistoryPageRequest{
			Cursor: chunk.Next,
			Limit:  deliveryChunkLimit(limit - len(page.Deliveries)),
		}
	}
	// Cancellation after the last real read still discards the page. A caller
	// that canceled must not hear a successful handoff from the call it
	// interrupted, not even the empty handoff of an empty page.
	if err := ctx.Err(); err != nil {
		return DeliveryPage{}, fmt.Errorf("resident: read deliveries: %w", err)
	}
	return page, nil
}

// deliveryChunkLimit caps one retained read at the records still wanting
// deliveries, and at the chunk cap.
func deliveryChunkLimit(remaining int) int {
	if remaining < deliveryPageChunk {
		return remaining
	}
	return deliveryPageChunk
}

// bindDeliveryCursor holds a nonempty cursor to the exact world and recipient
// it claims to continue.
func bindDeliveryCursor(cursor DeliveryCursor, run spec.RunID, scripture spec.Hash, self spec.SelfID) error {
	if cursor.RunID != run || cursor.Scripture != scripture {
		return fmt.Errorf("%w: cursor binds run %s scripture %s where this world is run %s scripture %s",
			ErrConflict, cursor.RunID, cursor.Scripture, run, scripture)
	}
	if cursor.SelfID != self {
		return fmt.Errorf("%w: cursor names recipient %s, not %s", ErrConflict, cursor.SelfID, self)
	}
	if cursor.DeliveryEventID == "" {
		return fmt.Errorf("%w: cursor names no delivery event", ErrInvalidRequest)
	}
	return nil
}

// validateDeliveryAnchor holds the record a public cursor named to the same
// claims a page holds a delivery to. The retained read has already found the
// record by its event id, so only the claims the cursor itself must carry
// remain, in the order they were always asked: this run, a delivery filed for
// this recipient, and a delivery this scripture decodes as the recipient's
// own. The order matters: a missing recipient is refused before the converter
// ever reads the scripture, so a deed wrong in both is refused as unaddressed.
func validateDeliveryAnchor(deed chronos.AionDecree, self spec.SelfID, run spec.RunID, scripture spec.Hash) error {
	if deed.Event.RunID != run {
		return fmt.Errorf("%w: cursor delivery event %s belongs to run %s, not %s",
			ErrConflict, deed.Event.EventID, deed.Event.RunID, run)
	}
	value, present := deed.Percepts[string(self)]
	if !present {
		return fmt.Errorf("%w: cursor delivery event %s carries no delivery to %s",
			ErrNoPercept, deed.Event.EventID, self)
	}
	delivery, err := deliveryFromDeed(deed, value, run, scripture)
	if err != nil {
		return err
	}
	if delivery.Percept.SelfID != self {
		return fmt.Errorf("%w: cursor delivery event %s belongs to %s, not %s",
			ErrConflict, deed.Event.EventID, delivery.Percept.SelfID, self)
	}
	return nil
}

// canonicalDeliveryLength measures one delivery the way the page budget counts
// it: the exact bytes its canonical rendering occupies.
func canonicalDeliveryLength(delivery genesis.ObservationDelivery) (int, error) {
	canonical, err := spec.CanonicalBytes(delivery)
	if err != nil {
		return 0, fmt.Errorf("resident: render page delivery: %w", err)
	}
	return len(canonical), nil
}
