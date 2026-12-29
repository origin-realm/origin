package supervision

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

var errMemoryCoverage = fmt.Errorf("%w: local memory does not match recorded deliveries", ErrConflict)

// Index actual original pairs only. A projection can include later records;
// the full store audit (including roots and revisions) remains separate.
func originalAcknowledgements(state State) (map[string]string, bool) {
	saved := make(map[string]string)
	all := len(state.Memory.Records) == len(state.Memory.Acks)
	for i, record := range state.Memory.Records {
		if record.Kind == "correction" {
			continue
		}
		if i >= len(state.Memory.Acks) || record.Kind != "" || record.RunID != state.RunID ||
			record.Scripture != state.Scripture || record.Delivery.MemoryReceipt == nil {
			all = false
			continue
		}
		ack := state.Memory.Acks[i]
		if ack.ReceiptID == "" || ack.RecordID != record.RecordID || ack.ReceiptID != record.Delivery.MemoryReceipt.ReceiptID || saved[ack.ReceiptID] != "" {
			all = false
			continue
		}
		saved[ack.ReceiptID] = ack.RecordID
	}
	return saved, all
}

// One original per recipient standing and delivering event. Index the
// source, not a claimed receipt ID: a second version with another ID must
// not enter a resident's next instruction as an additional experience.
type deliverySlot struct {
	self  spec.SelfID
	body  spec.IncarnationID
	epoch spec.MindEpochID
	event spec.EventID
}

type recordedOriginals map[deliverySlot]int

func (saved recordedOriginals) covers(state State, deed chronos.AionDecree, request resident.Request, finalized bool) bool {
	slot := deliverySlot{request.SelfID, request.IncarnationID, request.MindEpochID, deed.Event.EventID}
	index, stored := saved[slot]
	if _, present := deed.Percepts[string(request.SelfID)]; !present {
		return !stored
	}
	delivery, err := resident.RecordedDelivery(deed, state.RunID, state.Scripture, request)
	if errors.Is(err, resident.ErrOtherStanding) || (err == nil && delivery.MemoryReceipt == nil) {
		return !stored
	}
	if err != nil {
		return false
	}
	if !stored {
		return !finalized
	}
	if index < 0 || index >= len(state.Memory.Acks) {
		return false
	}
	existing := state.Memory.Records[index]
	original := originalMemoryRecord(state, delivery, existing.Version)
	ack, err := memoryRetry(state.Memory.Acks[index:index+1], existing, original)
	if err != nil || ack.ReceiptID != delivery.MemoryReceipt.ReceiptID {
		return false
	}
	delete(saved, slot) // only the local comparison index
	return true
}

// A full cut must also account for active originals with no matching
// event. The latest actual delivery distinguishes other standings and
// lets us check bootstrap records even before the first phase.
func (saved recordedOriginals) checkRemaining(state State, history []chronos.AionDecree) error {
	latest := make(map[spec.SelfID]int)
	positions := make(map[spec.EventID]int, len(saved))
	for slot := range saved {
		positions[slot.event] = -1
	}
	for i, deed := range history {
		if _, needed := positions[deed.Event.EventID]; needed {
			positions[deed.Event.EventID] = i
		}
		for _, member := range state.Config.Residents {
			if _, present := deed.Percepts[string(member.SelfID)]; present {
				latest[member.SelfID] = i
			}
		}
	}
	if pending := state.Correction; pending != nil {
		last, known := latest[pending.SelfID]
		if !known || !validPendingCorrection(state, history[last], *pending) {
			return fmt.Errorf("%w: pending correction", errMemoryCoverage)
		}
	}
	for slot := range saved {
		last, known := latest[slot.self]
		if !known {
			continue
		}
		request := resident.Request{SelfID: slot.self, IncarnationID: slot.body, MindEpochID: slot.epoch}
		_, err := resident.RecordedDelivery(history[last], state.RunID, state.Scripture, request)
		if errors.Is(err, resident.ErrOtherStanding) {
			continue
		}
		pos := positions[slot.event]
		if err != nil || pos < 0 || !saved.covers(state, history[pos], request, true) {
			return errMemoryCoverage
		}
	}
	return nil
}

// A recovery intention must be the exact correction the Host could have
// planned. Rehearse the ordinary append (or its logical retry) on an owned
// copy; do not turn an unverified pending item into a new original.
func validPendingCorrection(state State, latest chronos.AionDecree, pending MemoryRecord) bool {
	if pending.Kind != "correction" || len(pending.DerivedFrom) != 1 || pending.RunID != state.RunID || pending.Scripture != state.Scripture {
		return false
	}
	want, err := correctionIntent(state, pending.RecordID, pending.Supersedes, pending.DerivedFrom[0])
	if err != nil || !equalValue(want, pending) {
		return false
	}
	request := resident.Request{SelfID: want.SelfID, IncarnationID: want.IncarnationID, MindEpochID: want.MindEpochID}
	delivery, err := resident.RecordedDelivery(latest, state.RunID, state.Scripture, request)
	if err != nil || delivery.MemoryReceipt == nil {
		return false
	}
	_, _, err = AppendMemory(state, recordedEligibility(want), want)
	return err == nil
}

// Missing receipts are a contradiction only after finalization. Existing
// originals must agree with recovery even while more deliveries are pending.
func checkFinalizedMemory(state State, history []chronos.AionDecree, full bool) error {
	if !populationJournal(state.Config.StoreFormat) {
		return nil
	}
	saved := make(recordedOriginals, len(state.Memory.Records))
	for i, r := range state.Memory.Records {
		if r.Kind == "correction" || r.RunID != state.RunID || r.Scripture != state.Scripture {
			continue
		}
		slot := deliverySlot{r.SelfID, r.IncarnationID, r.MindEpochID, r.Delivery.Percept.DeliveryEventID}
		if _, exists := saved[slot]; exists {
			saved[slot] = -1 // reject only if this slot is in the checked prefix
		} else {
			saved[slot] = i
		}
	}
	start := 0 // The first phase also covers the initial deliveries.
	for i, phase := range state.Phases {
		if phase.Completion == nil {
			break
		}
		if phase.Status != PhaseComplete && i != len(state.Phases)-1 {
			return fmt.Errorf("%w: phase %d not finalized before its successor", errMemoryCoverage, i+1)
		}
		// acknowledgedHistory has already matched each proposal to its
		// actual world cause. Bind its request before excluding other epochs.
		for _, attempt := range phase.Attempts {
			if resident.CheckRecordedProposal(attempt) != nil {
				return fmt.Errorf("%w: phase %d request differs from its recorded proposal", errMemoryCoverage, i+1)
			}
		}
		end := phase.Completion.HistoryCount
		for _, deed := range history[start:end] {
			for _, request := range phase.Plan.Requests {
				if !saved.covers(state, deed, request, phase.Status == PhaseComplete) {
					return fmt.Errorf("%w: phase %d", errMemoryCoverage, i+1)
				}
			}
		}
		start = end
	}
	if full && (len(saved) > 0 || state.Correction != nil) {
		return saved.checkRemaining(state, history)
	}
	return nil
}
