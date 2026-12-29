// Package recorded checks the common observation wire used by resident readers.
package recorded

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

var (
	ErrInvalidRequest = errors.New("resident: invalid request")
	ErrConflict       = errors.New("resident: attempt conflicts with durable record")
)

// EventBinding is the part of a delivering event that must match its percept.
type EventBinding struct {
	EventID         spec.EventID
	RunID           spec.RunID
	AionContentHash spec.Hash
	WorldTime       spec.WorldMoment
}

// Decode checks a stored observation against its delivering event. Callers
// select the source and enforce the recipient or standing they requested.
func Decode(event spec.Decree, value any, run spec.RunID, scripture spec.Hash) (genesis.ObservationDelivery, error) {
	return DecodeBound(EventBinding{
		EventID: event.EventID, RunID: event.RunID,
		AionContentHash: event.AionContentHash, WorldTime: event.WorldTime,
	}, value, run, scripture)
}

// DecodeBound checks an observation against the event coordinates used by
// Decode, without needing a full event.
func DecodeBound(event EventBinding, value any, run spec.RunID, scripture spec.Hash) (genesis.ObservationDelivery, error) {
	if event.RunID != run || event.AionContentHash != scripture {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: delivery event run or scripture differs", ErrConflict)
	}
	raw, err := spec.CanonicalBytes(value)
	if err != nil {
		return genesis.ObservationDelivery{}, fmt.Errorf("resident: render observation delivery: %w", err)
	}
	var delivery genesis.ObservationDelivery
	if err := json.Unmarshal(raw, &delivery); err != nil {
		return genesis.ObservationDelivery{}, fmt.Errorf("resident: read observation delivery: %w", err)
	}
	if err := delivery.Percept.Sanctify(); err != nil {
		return genesis.ObservationDelivery{}, fmt.Errorf("resident: refuse observation delivery: %w", err)
	}
	if delivery.Percept.DeliveryEventID != event.EventID || delivery.Percept.WorldTime != event.WorldTime {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: percept does not name its delivering deed", ErrConflict)
	}
	if delivery.MemoryReceipt != nil {
		if err := delivery.MemoryReceipt.Sanctify(); err != nil {
			return genesis.ObservationDelivery{}, fmt.Errorf("resident: refuse memory receipt: %w", err)
		}
		if err := checkReceipt(delivery, event.EventID); err != nil {
			return genesis.ObservationDelivery{}, err
		}
	}
	// Unmarshal already owns these bytes. In particular [] and null are
	// distinct preimages of the memory receipt just checked above.
	return delivery, nil
}

type memoryHead struct {
	PriorHead spec.Hash    `json:"prior_head"`
	Percept   spec.Percept `json:"percept"`
}

func checkReceipt(delivery genesis.ObservationDelivery, committedBy spec.EventID) error {
	receipt := delivery.MemoryReceipt
	if receipt == nil {
		return nil
	}
	if receipt.PerceptEventID != delivery.Percept.DeliveryEventID ||
		receipt.MindEpochID != delivery.Percept.MindEpochID || receipt.CommittedBy != committedBy {
		return fmt.Errorf("%w: memory receipt does not name its percept, epoch, and committing deed", ErrConflict)
	}
	want, err := spec.CanonicalDigest(memoryHead{PriorHead: receipt.PriorHead, Percept: delivery.Percept})
	if err != nil {
		return fmt.Errorf("%w: seal delivered memory head: %v", ErrInvalidRequest, err)
	}
	if receipt.NewHead != want {
		return fmt.Errorf("%w: memory receipt new head does not seal its prior head and percept", ErrConflict)
	}
	return nil
}
