package resident

import (
	"context"
	"fmt"
	"strconv"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const journalDeliveryCursorVersion = "origin.delivery.cursor/1"

// JournalDeliveryCursor binds a delivery to one exact physical journal cut.
// PayloadDigest covers the entire canonical deed, including every Percept.
// DeliveryEventID only locates a candidate. It grants no access by itself.
type JournalDeliveryCursor struct {
	Version         string       `json:"v"`
	RunID           spec.RunID   `json:"run_id"`
	Scripture       spec.Hash    `json:"scripture"`
	SelfID          spec.SelfID  `json:"self_id"`
	DeliveryEventID spec.EventID `json:"delivery_event_id"`
	PrefixRoot      spec.Hash    `json:"prefix_root"`
	Position        string       `json:"position"`
	PayloadDigest   spec.Hash    `json:"payload_digest"`
}

// Validate checks the cursor's format. ReadJournalDeliveries checks its proof
// against the selected journal. A legacy four-field cursor lacks that proof.
func (cursor JournalDeliveryCursor) Validate() error {
	position, err := strconv.ParseUint(cursor.Position, 10, 64)
	if err != nil || position == 0 || strconv.FormatUint(position, 10) != cursor.Position ||
		cursor.Version != journalDeliveryCursorVersion || cursor.RunID == "" ||
		cursor.Scripture == "" || cursor.SelfID == "" || cursor.DeliveryEventID == "" ||
		cursor.PrefixRoot == "" || cursor.PayloadDigest == "" {
		return fmt.Errorf("%w: delivery cursor needs a versioned journal anchor", ErrInvalidRequest)
	}
	return nil
}

type JournalDeliveryPage struct {
	Deliveries []genesis.ObservationDelivery `json:"deliveries"`
	Next       JournalDeliveryCursor         `json:"next"`
}

// ReadJournalDeliveries pages one already verified journal snapshot. A new
// snapshot can continue a cursor only if its physical prefix and full endpoint
// match. Verification belongs to opening the snapshot, once for all its pages.
func ReadJournalDeliveries(ctx context.Context, history *kernel.VerifiedJournalHistory, self spec.SelfID,
	cursor JournalDeliveryCursor, limit, maxBytes int) (JournalDeliveryPage, error) {
	if err := validateDeliveryPageRequest(ctx, self, limit, maxBytes); err != nil {
		return JournalDeliveryPage{}, err
	}
	run, scripture := history.World()
	if run == "" {
		return JournalDeliveryPage{}, fmt.Errorf("%w: delivery page requires a verified journal", ErrInvalidRequest)
	}
	proof := deliveryPageProof{}
	locator := DeliveryCursor{}
	if cursor != (JournalDeliveryCursor{}) {
		if err := cursor.Validate(); err != nil {
			return JournalDeliveryPage{}, err
		}
		locator = DeliveryCursor{RunID: cursor.RunID, Scripture: cursor.Scripture, SelfID: cursor.SelfID, DeliveryEventID: cursor.DeliveryEventID}
		if err := bindDeliveryCursor(locator, run, scripture, self); err != nil {
			return JournalDeliveryPage{}, err
		}
		proof.match = func(deed chronos.AionDecree) error {
			observed, err := journalDeliveryAnchor(history, self, deed)
			if err != nil {
				return err
			}
			if observed != cursor {
				return fmt.Errorf("%w: delivery cursor does not match its journal anchor", ErrConflict)
			}
			return nil
		}
	}
	page, err := readBoundDeliveryPage(ctx, history.ReadHistoryPage, self, locator, limit, maxBytes, run, scripture, &proof)
	if err != nil {
		return JournalDeliveryPage{}, err
	}
	next := cursor
	if proof.last != nil {
		next, err = journalDeliveryAnchor(history, self, *proof.last)
		if err != nil {
			return JournalDeliveryPage{}, err
		}
	}
	return JournalDeliveryPage{Deliveries: page.Deliveries, Next: next}, nil
}

func journalDeliveryAnchor(history *kernel.VerifiedJournalHistory, self spec.SelfID, deed chronos.AionDecree) (JournalDeliveryCursor, error) {
	anchor, err := history.PrefixAnchor(deed.Event.LedgerPosition)
	if err != nil {
		return JournalDeliveryCursor{}, err
	}
	payload, err := spec.CanonicalDigest(deed)
	if err != nil {
		return JournalDeliveryCursor{}, err
	}
	return JournalDeliveryCursor{
		Version: journalDeliveryCursorVersion, RunID: deed.Event.RunID, Scripture: deed.Event.AionContentHash,
		SelfID: self, DeliveryEventID: deed.Event.EventID, PrefixRoot: anchor.PrefixRoot,
		Position: strconv.FormatUint(uint64(anchor.Position), 10), PayloadDigest: payload,
	}, nil
}
