package supervision

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// The containing context already carries the record ID and the one
// authenticated delivery event. Never expose a reason, peer or raw prayer.
type ownDecision struct {
	Answer  string `json:"answer"`
	Outcome string `json:"outcome"`
}

// The surrounding paired-history check verifies each completed phase
// against its exact batch before the following request is used. Join by
// prayer ID, not by position: a batch need not settle in roster order.
func priorDecision(previous PhaseRecord, e Eligibility) (*ownDecision, spec.EventID, error) {
	if previous.Status != PhaseComplete || previous.Completion == nil || previous.Hold != nil ||
		previous.Plan.RunID != e.RunID || previous.Plan.Scripture != e.Scripture {
		return nil, "", ErrConflict
	}
	for _, a := range previous.Attempts {
		r := a.Request
		if r.SelfID != e.SelfID {
			continue
		}
		if a.RunID != e.RunID || a.Scripture != e.Scripture || r.IncarnationID != e.IncarnationID ||
			r.MindEpochID != e.MindEpochID || r.Content != nil || resident.CheckRecordedProposal(a) != nil {
			return nil, "", ErrConflict
		}
		for _, o := range previous.Completion.Outcomes {
			if o.PrayerID == r.PrayerID && o.EventID != "" && (o.Type == "granted" || o.Type == "denied") {
				return &ownDecision{a.Answer, o.Type}, o.EventID, nil
			}
		}
	}
	return nil, "", ErrConflict
}

func selectedDecision(state State, e Eligibility, eligible []MemoryRecord) (*ownDecision, error) {
	if state.Config.PopulationVersion != DeclaredPopulationVersion || state.RunID != e.RunID ||
		state.Scripture != e.Scripture || state.WorkAuthority != nil {
		return nil, ErrMemoryPolicy
	}
	var allowed bool
	for _, s := range state.Config.Residents {
		if s.SelfID == e.SelfID && s.Content == nil && s.Limits == e.Limits {
			allowed = true
		}
	}
	if !allowed {
		return nil, ErrMemoryPolicy
	}
	n := len(state.Phases)
	// A request is computed both before its plan is stored and on recovery
	// with the open plan present. Neither can see a pending proposal.
	if n > 0 && state.Phases[n-1].Completion == nil {
		n--
	}
	if n == 0 {
		return nil, nil
	}
	d, id, err := priorDecision(state.Phases[n-1], e)
	if err != nil {
		return nil, err
	}
	if len(eligible) == 0 || eligible[len(eligible)-1].Kind != "" || eligible[len(eligible)-1].Delivery.Percept.DeliveryEventID != id {
		return nil, fmt.Errorf("%w: previous choice has no current original delivery", ErrMemoryPolicy)
	}
	return d, nil
}

// Recheck the frozen projection even for completed phases, using only that
// request's prehistory. Raw MemoryRecord.Outcome is never a source.
func checkDecisionHistory(state State, index int, before []chronos.AionDecree) error {
	for i, member := range state.Config.Residents {
		if member.Limits.Projection != MemoryProjectionV2 {
			continue
		}
		phase := state.Phases[index]
		req := phase.Plan.Requests[i]
		var doc instructionDocument
		var rows []memoryContext
		if json.Unmarshal([]byte(req.Instruction), &doc) != nil || json.Unmarshal(doc.Memory, &rows) != nil ||
			len(rows) > member.Limits.Records || len(doc.Memory) > member.Limits.Bytes || !equalValue(doc.Task, member.Task) {
			return ErrConflict
		}
		var decision *ownDecision
		var id spec.EventID
		if index > 0 {
			e := Eligibility{RunID: state.RunID, Scripture: state.Scripture, SelfID: req.SelfID, IncarnationID: req.IncarnationID, MindEpochID: req.MindEpochID}
			var err error
			decision, id, err = priorDecision(state.Phases[index-1], e)
			if err != nil || len(rows) == 0 {
				return ErrConflict
			}
		}
		var version uint64
		for j, r := range rows {
			saved, ok := memoryByID(state.Memory.Records, r.RecordID)
			if !ok || saved.Version <= version || saved.SelfID != req.SelfID || saved.IncarnationID != req.IncarnationID || saved.MindEpochID != req.MindEpochID ||
				saved.RunID != state.RunID || saved.Scripture != state.Scripture || len(saved.Evidence) != 1 {
				return ErrConflict
			}
			version = saved.Version
			latest := j == len(rows)-1 && decision != nil
			if latest && (saved.Kind != "" || saved.Evidence[0] != id) {
				return ErrConflict
			}
			rows[j] = projectedObservation(saved)
			if latest {
				rows[j].Decision = decision
			}
			found := false
			for k := len(before) - 1; k >= 0; k-- {
				if _, ok := before[k].Percepts[string(req.SelfID)]; !ok {
					continue
				}
				if !latest && before[k].Event.EventID != saved.Evidence[0] {
					continue
				}
				v, err := resident.RecordedDelivery(before[k], state.RunID, state.Scripture, req)
				if err != nil || v.MemoryReceipt == nil || v.Percept.DeliveryEventID != saved.Evidence[0] || !bytes.Equal(v.Percept.Observation, saved.Content) {
					return ErrConflict
				}
				found = true
				break
			}
			if !found {
				return ErrConflict
			}
		}
		// Only row identifiers came from the saved instruction. Re-render
		// from the authorized records and the checked previous outcome.
		canonical, err := spec.CanonicalBytes(rows)
		if err != nil {
			return err
		}
		rebuilt, err := renderInstruction(member.Task, canonical)
		if err != nil || rebuilt != req.Instruction {
			return ErrConflict
		}
	}
	return nil
}
