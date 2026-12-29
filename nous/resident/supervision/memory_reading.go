package supervision

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/nous/resident"
)

// A phase acknowledgement covers the world effect, not local ingestion.
// Call only after completedHistory has checked this pair. This message is
// operator guidance, never a replay, a capacity test, or permission to act.
func memoryAdvice(state State, history []chronos.AionDecree) string {
	if len(state.Phases) == 0 {
		return ""
	}
	last := state.Phases[len(state.Phases)-1]
	if last.Status != PhaseMemory || last.Completion == nil {
		return ""
	}
	count := "Local memory acknowledgements pending: unknown."
	if saved, total, known := receiptCounts(state, last.Plan.Requests, history); known {
		count = fmt.Sprintf("Local memory acknowledgements: %d/%d (%d pending).", saved, total, total-saved)
	}
	return fmt.Sprintf("Phase %d: world acknowledgement recorded, phase not finished. %s Do not ask residents again or resubmit this phase. No new turn until memory recovery and phase finalization succeed.", len(state.Phases), count)
}

// The unbound inspector already validated the memory chain and the full
// stored cut. This reading neither reopens a file nor authorizes a turn.
func storedPopulationSummary(state State, history []chronos.AionDecree, advice string) string {
	status := fmt.Sprintf("Journal: %d; residents: %d; revision: %d; world records: %d.", state.Config.StoreFormat, len(state.Config.Residents), state.Revision, len(history))
	if len(state.Phases) == 0 {
		return status + "\nNo recorded phase. Local memory acknowledgements: unknown."
	}
	if advice != "" {
		return status + "\n" + advice
	}
	last := state.Phases[len(state.Phases)-1]
	status += fmt.Sprintf("\nRecorded phase %d of %d: %s.", len(state.Phases), state.Config.PhaseLimit, last.Status)
	if state.Correction != nil {
		status += " A correction is pending."
	}
	if last.Status == PhaseComplete && last.Completion != nil && last.Completion.HistoryCount == len(history) {
		if saved, total, known := checkedReceiptCounts(state, last.Plan.Requests, history); known {
			status += fmt.Sprintf(" Original memory acknowledgements: %d/%d.", saved, total)
			if saved < total {
				status += " The recorded completion does not cover every receipt. Do not resubmit."
			}
			return status
		}
	}
	return status + " Original memory acknowledgements: unknown."
}

func receiptCounts(state State, requests []resident.Request, history []chronos.AionDecree) (int, int, bool) {
	if validateMemoryState(state) != nil {
		return 0, 0, false
	}
	return checkedReceiptCounts(state, requests, history)
}

// Compare original receipt identities, not raw record counts. A correction
// reuses a source delivery; it neither fills a gap nor creates another debt.
// A receiptless or mismatched standing cannot establish a count here.
func checkedReceiptCounts(state State, requests []resident.Request, history []chronos.AionDecree) (int, int, bool) {
	saved, all := originalAcknowledgements(state)
	if !all {
		return 0, 0, false
	}
	seen := make(map[string]bool)
	matched := 0
	for _, deed := range history {
		for _, request := range requests {
			if _, present := deed.Percepts[string(request.SelfID)]; !present {
				continue
			}
			id, err := resident.RecordedReceiptID(deed, state.RunID, state.Scripture, request)
			if err != nil || id == "" || seen[id] {
				return 0, 0, false
			}
			seen[id] = true
			if record, ok := saved[id]; ok {
				if record != "experience:"+string(request.SelfID)+":"+string(deed.Event.EventID) {
					return 0, 0, false
				}
				matched++
			}
		}
	}
	return matched, len(seen), matched == len(saved) && len(seen) > 0
}
