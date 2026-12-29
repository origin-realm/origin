package supervision

import (
	"fmt"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/diagnostics"
	"github.com/origin-realm/origin/proto/spec"
	"time"
)

// validateMemoryState reconstructs every local root and the original durable
// acknowledgement. Canonical receipt heads and local store roots are distinct.
func validateMemoryState(state State) error {
	if len(state.Memory.Records) != len(state.Memory.Acks) || len(state.Memory.Records) > memoryCapacity(state.Config) {
		return ErrConflict
	}
	rebuilt := State{Config: state.Config, Memory: MemoryState{Root: spec.ZeroDigest, Records: []MemoryRecord{}, Acks: []MemoryAck{}}}
	var lastRevision uint64
	for index, record := range state.Memory.Records {
		ack := state.Memory.Acks[index]
		if ack.StoreRevision == 0 || ack.StoreRevision <= lastRevision || ack.StoreRevision > state.Revision {
			return fmt.Errorf("%w: memory acknowledgement revision", ErrConflict)
		}
		rebuilt.Revision = ack.StoreRevision - 1
		next, err := replayMemoryAppend(rebuilt, record, ack)
		if err != nil {
			return err
		}
		rebuilt = next
		lastRevision = ack.StoreRevision
	}
	root := state.Memory.Root
	if root == "" {
		root = spec.ZeroDigest
	}
	if rebuilt.Memory.Root != root {
		return fmt.Errorf("%w: memory store root differs", ErrConflict)
	}
	return nil
}

// replayMemoryAppend extends a private, already verified memory prefix by one
// sealed record. The caller supplies the revision before this append.
func replayMemoryAppend(prior State, record MemoryRecord, ack MemoryAck) (State, error) {
	if err := validateMemoryAppend(recordedEligibility(record), record); err != nil {
		return State{}, err
	}
	next, expected, err := appendOwnedMemory(prior, record)
	if err != nil {
		return State{}, err
	}
	if expected != ack {
		return State{}, fmt.Errorf("%w: memory acknowledgement differs", ErrConflict)
	}
	return next, nil
}

func recordedEligibility(record MemoryRecord) Eligibility {
	return Eligibility{RunID: record.RunID, Scripture: record.Scripture, SelfID: record.SelfID, IncarnationID: record.IncarnationID, MindEpochID: record.MindEpochID, Policy: spec.MemoryEdict{Mode: spec.MemoryModeEncodedExperience, RequiresReceipt: true}, Limits: SelectionLimits{Records: 32, Bytes: 16384}}
}

// The delivery has already been checked against the event and standing.
// Both ingestion and offline retry comparison use this exact original.
func originalMemoryRecord(state State, delivery genesis.ObservationDelivery, version uint64) MemoryRecord {
	p := delivery.Percept
	return MemoryRecord{
		RecordID: "experience:" + string(p.SelfID) + ":" + string(p.DeliveryEventID), Version: version,
		SelfID: p.SelfID, IncarnationID: p.IncarnationID, MindEpochID: p.MindEpochID,
		RunID: state.RunID, Scripture: state.Scripture, Delivery: delivery,
		Content: p.Observation, Evidence: []spec.EventID{p.DeliveryEventID},
	}
}

func (host *Host) finishMemory() (failure error) {
	started := time.Now()
	completed := false
	defer func() { host.measured(diagnostics.OperationMemory, started, !completed || failure != nil) }()
	// Never ingest an unacknowledged authoritative suffix, even when it contains
	// apparently complete resident outcomes.
	history := host.runtime.History()
	if err := completedHistory(host.state, history); err != nil {
		return err
	}
	// Reuse only a successful check of the same owned memory state. An
	// injected Store may run other code during a commit.
	reuseMemoryCheck := host.usesOwnFileStore()
	memoryVerified := false
	for _, deed := range history {
		for _, member := range host.state.Config.Residents {
			if _, present := deed.Percepts[string(member.SelfID)]; !present {
				continue
			}
			delivery, err := resident.DeliveryAt(host.runtime, member.SelfID, deed.Event.EventID)
			if err != nil {
				return err
			}
			eligibility, err := host.recordedEligibility(member.SelfID, member.Limits)
			if err != nil {
				return err
			}
			if (delivery.MemoryReceipt != nil) != eligibility.Policy.Remembers() {
				return ErrMemoryPolicy
			}
			if !eligibility.Policy.Remembers() {
				continue
			}
			if delivery.Percept.IncarnationID != eligibility.IncarnationID || delivery.Percept.MindEpochID != eligibility.MindEpochID {
				continue
			}
			record := originalMemoryRecord(host.state, delivery, uint64(len(host.state.Memory.Records)+1))
			if existing, present := memoryByID(host.state.Memory.Records, record.RecordID); present {
				record.Version = existing.Version
				// Only this installation's unchanged, verified state can
				// answer a retry in place. No State escapes this read.
				if memoryVerified {
					if err := validateMemoryAppend(eligibility, record); err != nil {
						return err
					}
					if _, err := memoryRetry(host.state.Memory.Acks, existing, record); err != nil {
						return err
					}
					continue
				}
			}
			var next State
			if memoryVerified {
				next, _, err = appendMemoryUnchecked(host.state, eligibility, record)
			} else {
				next, _, err = AppendMemory(host.state, eligibility, record)
			}
			if err != nil {
				return err
			}
			if len(next.Memory.Records) == len(host.state.Memory.Records) {
				memoryVerified = reuseMemoryCheck
				continue
			}
			if err := host.save(next, "memory-appended"); err != nil {
				return err
			}
			memoryVerified = false
		}
	}
	if len(host.state.Phases) > 0 {
		index := len(host.state.Phases) - 1
		if host.state.Phases[index].Completion != nil && host.state.Phases[index].Status != PhaseComplete {
			next := host.state.Phases[index]
			next.Status = PhaseComplete
			if err := host.savePhase(index, next, "phase-complete"); err != nil {
				return err
			}
		}
	}
	completed = true
	return nil
}

// Build the same intention for a new correction and its read-only audit,
// including the already-appended, not-yet-cleared recovery window.
func correctionIntent(state State, identity, expectedBase, sourceID string) (MemoryRecord, error) {
	if len(state.Phases) > 0 && state.Phases[len(state.Phases)-1].Status != PhaseComplete {
		return MemoryRecord{}, ErrHeld
	}
	source, ok := memoryByID(state.Memory.Records, sourceID)
	if !ok || source.Kind == "correction" || identity == "" {
		return MemoryRecord{}, ErrInvalid
	}
	record := owned(source)
	record.RecordID = identity
	record.Kind = "correction"
	record.Version = uint64(len(state.Memory.Records) + 1)
	record.RecordDigest = ""
	record.Supersedes = expectedBase
	record.DerivedFrom = []string{sourceID}
	if existing, present := memoryByID(state.Memory.Records, identity); present {
		record.Version = existing.Version
	}
	return record, nil
}

// Correct appends an evidence-backed replacement of a specific memory version.
// Both the expected prior version and the newer source are explicit. Content
// is copied from the exact already-ingested legal observation, never arbitrary
// task text. A saved correction intent is completed idempotently after restart.
func (host *Host) Correct(identity, expectedBase, sourceID string) (MemoryAck, error) {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if err := host.check(); err != nil {
		return MemoryAck{}, err
	}
	record, err := correctionIntent(host.state, identity, expectedBase, sourceID)
	if err != nil {
		return MemoryAck{}, err
	}
	eligibility, err := host.eligibility(record.SelfID, SelectionLimits{Records: 32, Bytes: 16384})
	if err != nil {
		return MemoryAck{}, err
	}
	_, ack, err := AppendMemory(host.state, eligibility, record)
	if err != nil {
		return MemoryAck{}, err
	}
	if _, present := memoryByID(host.state.Memory.Records, identity); present {
		return ack, nil
	}
	if host.state.Correction != nil && !equalValue(host.state.Correction, &record) {
		return MemoryAck{}, ErrConflict
	}
	finishService, err := host.beginServiceEffect("memory", identity)
	if err != nil {
		return MemoryAck{}, err
	}
	next := ownState(host.state)
	next.Correction = &record
	if err := host.save(next, "correction-planned"); err != nil {
		return MemoryAck{}, finishService(err)
	}
	if err := host.finishCorrection(); err != nil {
		return MemoryAck{}, finishService(err)
	}
	for _, ack := range host.state.Memory.Acks {
		if ack.RecordID == identity {
			return ack, finishService(nil)
		}
	}
	return MemoryAck{}, finishService(ErrConflict)
}

func (host *Host) finishCorrection() error {
	if host.state.Correction == nil {
		return nil
	}
	record := owned(*host.state.Correction)
	eligibility, err := host.eligibility(record.SelfID, SelectionLimits{Records: 32, Bytes: 16384})
	if err != nil {
		return err
	}
	next, _, err := AppendMemory(host.state, eligibility, record)
	if err != nil {
		return err
	}
	if len(next.Memory.Records) > len(host.state.Memory.Records) {
		if err := host.save(next, "correction-appended"); err != nil {
			return err
		}
	}
	next = ownState(host.state)
	next.Correction = nil
	return host.save(next, "correction-complete")
}
