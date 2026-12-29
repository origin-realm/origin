// Package reading retrieves a resident's observation from an existing runtime.
// It does not issue requests, call a provider or change a memory store.
package reading

import (
	"errors"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident/internal/recorded"
	"github.com/origin-realm/origin/proto/spec"
)

var (
	// ErrInvalidRequest means the runtime, recipient or event is absent.
	ErrInvalidRequest = recorded.ErrInvalidRequest
	// ErrNoPercept means no delivery was available for this recipient and event.
	ErrNoPercept = errors.New("resident: no matching authorized percept")
	// ErrConflict means the delivery does not match its recorded identity.
	ErrConflict = recorded.ErrConflict
)

// DeliveryAt returns the complete authorized delivery for a specific recipient
// and event. It exposes owned values, including the already carved receipt.
func DeliveryAt(runtime *kernel.Runtime, self spec.SelfID, event spec.EventID) (genesis.ObservationDelivery, error) {
	if runtime == nil || self == "" || event == "" {
		return genesis.ObservationDelivery{}, ErrInvalidRequest
	}
	entry, err := runtime.ReadHistoryDeedPercept(event, self)
	if err != nil {
		// Exact delivery lookup does not distinguish unavailable history
		// from a missing delivery. Page callers have a separate error API.
		return genesis.ObservationDelivery{}, ErrNoPercept
	}
	delivery, err := recorded.DecodeBound(recorded.EventBinding{
		EventID: entry.EventID, RunID: entry.RunID,
		AionContentHash: entry.AionContentHash, WorldTime: entry.WorldTime,
	}, entry.Value, runtime.Run(), runtime.Scripture())
	if err != nil {
		return genesis.ObservationDelivery{}, err
	}
	if delivery.Percept.SelfID != self {
		return genesis.ObservationDelivery{}, ErrConflict
	}
	return delivery, nil
}
