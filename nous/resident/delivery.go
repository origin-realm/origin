package resident

import (
	"bytes"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident/internal/recorded"
	"github.com/origin-realm/origin/nous/resident/reading"
	"github.com/origin-realm/origin/proto/spec"
)

// LatestDelivery returns an owned copy of the latest authorized observation
// delivery for one request standing and checks the runtime's next moment
// around the history read. Hosts must serialize world effects with this read.
// The returned receipt is the receipt already carved
// with the delivery; this function does not acknowledge any external store.
func LatestDelivery(runtime *kernel.Runtime, request Request) (spec.WorldMoment, genesis.ObservationDelivery, error) {
	if runtime == nil {
		return 0, genesis.ObservationDelivery{}, fmt.Errorf("%w: runtime is nil", ErrInvalidRequest)
	}
	before, err := runtime.NextMoment()
	if err != nil {
		return 0, genesis.ObservationDelivery{}, fmt.Errorf("resident: read next moment: %w", err)
	}
	delivery, err := LatestRecordedDelivery(runtime, request)
	if err != nil {
		return 0, genesis.ObservationDelivery{}, err
	}
	after, err := runtime.NextMoment()
	if err != nil {
		return 0, genesis.ObservationDelivery{}, fmt.Errorf("resident: recheck next moment: %w", err)
	}
	if after != before {
		return 0, genesis.ObservationDelivery{}, fmt.Errorf("%w: moment moved from %d to %d while capturing delivery", ErrConflict, before, after)
	}
	return before, delivery, nil
}

// LatestRecordedDelivery checks the latest recorded observation and standing
// without asking whether the run can advance. It can be used to finish memory
// on a sealed run. For new work use LatestDelivery and its moment checks.
func LatestRecordedDelivery(runtime *kernel.Runtime, request Request) (genesis.ObservationDelivery, error) {
	if runtime == nil {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: runtime is nil", ErrInvalidRequest)
	}
	deed, found := runtime.ReadLatestPerceptDeed(request.SelfID)
	if !found {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w for %s", ErrNoPercept, request.SelfID)
	}
	value := deed.Percepts[string(request.SelfID)]
	delivery, err := deliveryFromDeed(deed, value, runtime.Run(), runtime.Scripture())
	if err != nil {
		return genesis.ObservationDelivery{}, err
	}
	percept := delivery.Percept
	if percept.SelfID != request.SelfID || percept.IncarnationID != request.IncarnationID ||
		percept.MindEpochID != request.MindEpochID {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: latest delivery belongs to %s/%s/%s",
			ErrNoPercept, percept.SelfID, percept.IncarnationID, percept.MindEpochID)
	}
	return delivery, nil
}

// DeliveryForRecord recovers the exact owned delivery that supplied a saved
// attempt input and verifies complete Percept correspondence.
func DeliveryForRecord(runtime *kernel.Runtime, record Record) (genesis.ObservationDelivery, error) {
	if runtime == nil {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: runtime is nil", ErrInvalidRequest)
	}
	if runtime.Run() != record.RunID || runtime.Scripture() != record.Scripture {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: saved delivery run or scripture differs", ErrConflict)
	}
	deed, err := runtime.ReadHistoryDeedWithError(record.Percept.DeliveryEventID)
	if err != nil {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: delivery event %s is unavailable", ErrNoPercept, record.Percept.DeliveryEventID)
	}
	value, present := deed.Percepts[string(record.Request.SelfID)]
	if !present {
		return genesis.ObservationDelivery{}, fmt.Errorf("%w: delivery event %s has no percept for %s", ErrNoPercept,
			record.Percept.DeliveryEventID, record.Request.SelfID)
	}
	delivery, err := deliveryFromDeed(deed, value, record.RunID, record.Scripture)
	if err != nil {
		return genesis.ObservationDelivery{}, err
	}
	if err := CheckRecordedPercept(record, delivery.Percept); err != nil {
		return genesis.ObservationDelivery{}, err
	}
	return delivery, nil
}

// CheckRecordedPercept compares an attempt's complete saved percept with an
// already validated delivery. It does not establish provenance or freshness
// and must not be used to verify a memory receipt.
func CheckRecordedPercept(record Record, delivered spec.Percept) error {
	want, err := spec.CanonicalBytes(record.Percept)
	if err != nil {
		return fmt.Errorf("%w: saved percept: %v", ErrInvalidRequest, err)
	}
	// V1/V2 attempts stored a zero-length list as null, including in the
	// provider input. Project only this local copy and only in that direction.
	if (record.Version == RecordVersion || record.Version == ContentRecordVersion) &&
		record.Percept.SourceEvents == nil && len(delivered.SourceEvents) == 0 {
		delivered.SourceEvents = nil
	}
	got, err := spec.CanonicalBytes(delivered)
	if err != nil {
		return fmt.Errorf("%w: delivered percept: %v", ErrInvalidRequest, err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%w: saved percept does not match delivery %s", ErrConflict, record.Percept.DeliveryEventID)
	}
	return nil
}

// DeliveryAt returns the complete authorized delivery for a specific recipient
// and event. It exposes owned values, including the already carved receipt.
func DeliveryAt(runtime *kernel.Runtime, self spec.SelfID, event spec.EventID) (genesis.ObservationDelivery, error) {
	return reading.DeliveryAt(runtime, self, event)
}

// ErrOtherStanding identifies a valid delivery for the same self but a
// different incarnation or mind epoch. It is not a malformed receipt.
var ErrOtherStanding = fmt.Errorf("%w: delivery belongs to a different standing", ErrConflict)

// RecordedReceiptID checks a caller-held deed against one recorded request
// standing. This is not replay or proof of a local memory acknowledgement.
// A receiptless delivery returns an empty ID; it proves no memory policy.
func RecordedReceiptID(deed chronos.AionDecree, run spec.RunID, scripture spec.Hash, request Request) (string, error) {
	delivery, err := RecordedDelivery(deed, run, scripture, request)
	if err != nil || delivery.MemoryReceipt == nil {
		return "", err
	}
	return delivery.MemoryReceipt.ReceiptID, nil
}

// CheckRecordedProposal uses the same proposal reconstruction as Restore.
// It does not verify a runtime or the surrounding history.
func CheckRecordedProposal(record Record) error {
	p, request := record.Percept, record.Request
	if record.Proposal == nil || p.SelfID != request.SelfID ||
		p.IncarnationID != request.IncarnationID || p.MindEpochID != request.MindEpochID {
		return ErrConflict
	}
	return validatePhase(record)
}

// RecordedDelivery checks the observation already in a caller-supplied
// deed, without treating it as a verified runtime or issuing any receipt.
func RecordedDelivery(deed chronos.AionDecree, run spec.RunID, scripture spec.Hash, request Request) (genesis.ObservationDelivery, error) {
	value, found := deed.Percepts[string(request.SelfID)]
	if !found {
		return genesis.ObservationDelivery{}, ErrNoPercept
	}
	delivery, err := deliveryFromDeed(deed, value, run, scripture)
	if err != nil {
		return genesis.ObservationDelivery{}, err
	}
	p := delivery.Percept
	if p.SelfID != request.SelfID {
		return genesis.ObservationDelivery{}, ErrConflict
	}
	if p.IncarnationID != request.IncarnationID || p.MindEpochID != request.MindEpochID {
		return genesis.ObservationDelivery{}, ErrOtherStanding
	}
	return delivery, nil
}

func deliveryFromDeed(deed chronos.AionDecree, value any, run spec.RunID, scripture spec.Hash) (genesis.ObservationDelivery, error) {
	return recorded.Decode(deed.Event, value, run, scripture)
}
