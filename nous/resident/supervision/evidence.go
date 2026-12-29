package supervision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

func historyMark(history []chronos.AionDecree) HistoryMark {
	if history == nil {
		history = []chronos.AionDecree{}
	}
	digest, err := spec.CanonicalDigest(history)
	if err != nil {
		panic(err)
	}
	mark := HistoryMark{Count: len(history), Digest: digest}
	if len(history) > 0 {
		mark.LastEventID = history[len(history)-1].Event.EventID
	}
	return mark
}

func matchesMark(history []chronos.AionDecree, mark HistoryMark) bool {
	return mark.Count >= 0 && mark.Count <= len(history) && historyMark(history[:mark.Count]) == mark
}

// ExactMembership compares complete canonical prayers, not merely identifiers
// or counts. It runs after Drain and before the one ProcessMoment call.
func ExactMembership(expected, actual []spec.Prayer) error {
	if len(expected) == 0 || len(expected) != len(actual) {
		return fmt.Errorf("%w: queue size differs from fixed roster", ErrConflict)
	}
	members := make(map[spec.PrayerID]spec.Prayer, len(expected))
	for _, prayer := range expected {
		if _, ok := members[prayer.IntentID]; ok {
			return fmt.Errorf("%w: duplicate expected prayer", ErrConflict)
		}
		members[prayer.IntentID] = prayer
	}
	for _, prayer := range actual {
		want, ok := members[prayer.IntentID]
		if !ok || !equalValue(want, prayer) {
			return fmt.Errorf("%w: missing, extra, changed or duplicate queue member", ErrConflict)
		}
		delete(members, prayer.IntentID)
	}
	if len(members) != 0 {
		return ErrConflict
	}
	return nil
}

// OutcomeFor binds one exact resident cause to one exact granted/denied result.
// It deliberately makes no statement about completion of the surrounding phase.
func OutcomeFor(history []chronos.AionDecree, expected spec.Prayer) (Outcome, error) {
	var expectedWire []byte
	matches := func(prayer spec.Prayer) bool {
		// intent_id is always encoded. A different decoded ID cannot match,
		// but the same ID still needs the complete canonical comparison.
		if prayer.IntentID != expected.IntentID {
			return false
		}
		candidate, err := spec.CanonicalBytes(prayer)
		if err != nil {
			return false
		}
		if expectedWire == nil {
			expectedWire, err = spec.CanonicalBytes(expected)
			if err != nil {
				return false
			}
		}
		return bytes.Equal(candidate, expectedWire)
	}
	causes := []spec.EventID{}
	for _, deed := range history {
		if deed.Event.Type != "prayer.resident-will" || deed.Event.RunID != expected.RunID || deed.Event.WorldTime != expected.RequestedAt {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if json.Unmarshal(deed.Event.Payload, &payload) == nil && matches(payload.Prayer) {
			causes = append(causes, deed.Event.EventID)
		}
	}
	if len(causes) != 1 {
		return Outcome{}, fmt.Errorf("%w: %s has %d exact causes", ErrConflict, expected.IntentID, len(causes))
	}
	found := []Outcome{}
	for _, deed := range history {
		if (deed.Event.Type != "granted" && deed.Event.Type != "denied") || deed.Event.RunID != expected.RunID || deed.Event.WorldTime != expected.RequestedAt || deed.Cause != causes[0] {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
			Reason string      `json:"reason"`
		}
		if json.Unmarshal(deed.Event.Payload, &payload) == nil && matches(payload.Prayer) {
			found = append(found, Outcome{PrayerID: expected.IntentID, Type: deed.Event.Type, Reason: payload.Reason, CauseID: causes[0], EventID: deed.Event.EventID})
		}
	}
	if len(found) != 1 {
		return Outcome{}, fmt.Errorf("%w: %s has %d exact outcomes", ErrConflict, expected.IntentID, len(found))
	}
	return found[0], nil
}

func planSeal(plan PhasePlan) spec.Hash {
	plan.PlanDigest = ""
	value, err := spec.CanonicalDigest(plan)
	if err != nil {
		panic(err)
	}
	return value
}

func completeRuntimePhase(plan PhasePlan, prayers []spec.Prayer, result []chronos.AionDecree, runtime *kernel.Runtime) (*PhaseCompletion, error) {
	mark, matched, err := runtime.MatchHistorySuffix(plan.PreHistoryCount, result)
	if !matched {
		return nil, fmt.Errorf("%w: returned batch differs from complete history suffix", ErrConflict)
	}
	if err != nil {
		panic(err) // Same canonicalization failure as historyMark after an exact match.
	}
	return phaseEvidence(plan, prayers, result, HistoryMark(mark), historyMark(result).Digest)
}

func phaseEvidence(plan PhasePlan, prayers []spec.Prayer, result []chronos.AionDecree, mark HistoryMark, resultDigest spec.Hash) (*PhaseCompletion, error) {
	completion := &PhaseCompletion{PlanDigest: plan.PlanDigest, HistoryCount: mark.Count, HistoryDigest: mark.Digest, ResultDigest: resultDigest, LastEventID: mark.LastEventID, Outcomes: []Outcome{}, DeliveryEventIDs: []spec.EventID{}}
	for _, prayer := range prayers {
		outcome, err := OutcomeFor(result, prayer)
		if err != nil {
			return nil, err
		}
		completion.Outcomes = append(completion.Outcomes, outcome)
	}
	for _, deed := range result {
		if len(deed.Percepts) > 0 {
			completion.DeliveryEventIDs = append(completion.DeliveryEventIDs, deed.Event.EventID)
		}
	}
	return completion, nil
}

// completedHistory refuses every unacknowledged authoritative suffix before a
// live journal is opened. Replay success and individual outcomes cannot stand
// in for a successful whole-operation return recorded by this Host.
func completedHistory(state State, history []chronos.AionDecree) error {
	return checkPairedHistory(state, history, false)
}

// Only full-installation readers can exclude records outside the supplied
// history. An earlier phase projection intentionally keeps the later store.
func completedInstallationHistory(state State, history []chronos.AionDecree) error {
	return checkPairedHistory(state, history, true)
}

func checkPairedHistory(state State, history []chronos.AionDecree, full bool) error {
	if err := acknowledgedHistory(state, history); err != nil {
		return err
	}
	return checkFinalizedMemory(state, history, full)
}

func acknowledgedHistory(state State, history []chronos.AionDecree) error {
	if _, err := validateWorkAuthority(state); err != nil {
		return err
	}
	if state.Revision > 0 {
		if err := validateConfig(state.Config); err != nil {
			return fmt.Errorf("%w: recovered configuration: %v", ErrConflict, err)
		}
		digest, err := spec.CanonicalDigest(state.Config)
		if err != nil || digest != state.ConfigDigest || state.RunID != state.Config.RunID || len(state.Phases) > state.Config.PhaseLimit {
			return fmt.Errorf("%w: recovered configuration or phase budget", ErrConflict)
		}
	}
	if len(state.Boundaries) > len(bootstrapKinds(state.Config)) || len(state.Phases) > MaximumPhases {
		return ErrConflict
	}
	if state.Config.PopulationVersion == DeclaredPopulationVersion {
		// Begin commits exactly one genesis deed. No other operation or
		// admission decision may be folded into this acknowledgement.
		if len(state.Boundaries) == 0 {
			if len(state.Phases) != 0 {
				return ErrConflict
			}
		} else {
			begin := state.Boundaries[0]
			if begin.Kind != "begin" || begin.Decision != nil ||
				(begin.After != nil && (begin.After.Count != 1 || len(history) == 0 || history[0].Event.Type != "administration.genesis")) {
				return ErrConflict
			}
		}
	}
	// Rebuild each claimed prefix from these deeds, in order. Never seed
	// the next check from an acknowledgement or look ahead into a later cut.
	fold := historyFold{mark: historyMark(history[:0])}
	for index, boundary := range state.Boundaries {
		if boundary.Before != fold.mark {
			return fmt.Errorf("%w: boundary prehistory", ErrConflict)
		}
		if boundary.After == nil {
			if index != len(state.Boundaries)-1 || len(state.Phases) != 0 {
				return ErrConflict
			}
			if len(history) != fold.mark.Count {
				return fmt.Errorf("%w: unacknowledged %s suffix", ErrHeld, boundary.Kind)
			}
			return nil
		}
		if boundary.After.Count <= fold.mark.Count || boundary.After.Count > len(history) {
			return fmt.Errorf("%w: boundary acknowledgement", ErrConflict)
		}
		digest, err := fold.advance(history[fold.mark.Count:boundary.After.Count])
		if err != nil {
			panic(err) // Same canonicalization failure as historyMark.
		}
		if *boundary.After != fold.mark || boundary.ResultDigest != digest {
			return fmt.Errorf("%w: boundary acknowledgement", ErrConflict)
		}
	}
	for index, phase := range state.Phases {
		expected, err := recoveredPhasePrayers(state, phase)
		if err != nil {
			return err
		}
		plan := phase.Plan
		if plan.PlanDigest != planSeal(plan) || plan.PreHistoryCount != fold.mark.Count || plan.PreHistoryDigest != fold.mark.Digest {
			return fmt.Errorf("%w: phase plan", ErrConflict)
		}
		if state.Config.PopulationVersion == DeclaredPopulationVersion {
			if err := checkDeliveredPrograms(state.Config, index, phase, history[:fold.mark.Count]); err != nil {
				return err
			}
			if err := checkDecisionHistory(state, index, history[:fold.mark.Count]); err != nil {
				return fmt.Errorf("%w: previous choice projection", err)
			}
		}
		if phase.Hold != nil {
			return fmt.Errorf("%w: %s", ErrHeld, phase.Hold.Reason)
		}
		if phase.Completion == nil {
			if phase.Status == PhaseComplete || phase.Status == PhaseMemory || index != len(state.Phases)-1 {
				return ErrConflict
			}
			if len(history) != fold.mark.Count {
				return fmt.Errorf("%w: unacknowledged phase suffix", ErrHeld)
			}
			return nil
		}
		ack := phase.Completion
		if ack.HistoryCount <= fold.mark.Count || ack.HistoryCount > len(history) {
			return fmt.Errorf("%w: phase completion count", ErrConflict)
		}
		if err := ExactMembership(expected, phase.Drained); err != nil {
			return err
		}
		// Unlike the live return, this batch IS the checked history suffix.
		// Rendering must still succeed before checking individual outcomes.
		batch := history[fold.mark.Count:ack.HistoryCount]
		digest, err := fold.advance(batch)
		if err != nil {
			return fmt.Errorf("%w: returned batch differs from complete history suffix", ErrConflict)
		}
		rebuilt, err := phaseEvidence(plan, phase.Drained, batch, fold.mark, digest)
		if err != nil {
			return err
		}
		if !equalValue(rebuilt, ack) {
			return fmt.Errorf("%w: complete phase acknowledgement conflicts", ErrConflict)
		}
	}
	if len(history) != fold.mark.Count {
		return fmt.Errorf("%w: unexplained history suffix", ErrHeld)
	}
	return nil
}

// A valid completion cannot turn an unknown or contradictory Host status into
// a supported recovery cut. The same shape governs Open, Inspect and Verify.
func validateRecoveredPhase(state State, phase PhaseRecord) error {
	_, err := recoveredPhasePrayers(state, phase)
	return err
}

// The returned prayers belong to this ordered attempt roster and this phase
// check only. Statuses that do not require saved proposals return no prayers.
func recoveredPhasePrayers(state State, phase PhaseRecord) ([]spec.Prayer, error) {
	switch phase.Status {
	case PhasePlanning, PhasePrepared, PhaseProposing, PhaseProposalsReady, PhaseQueueing, PhaseProcessing:
		if phase.Completion != nil {
			return nil, fmt.Errorf("%w: pre-completion phase carries an acknowledgement", ErrConflict)
		}
	case PhaseMemory, PhaseComplete:
		if phase.Completion == nil {
			return nil, fmt.Errorf("%w: completed phase lacks an acknowledgement", ErrConflict)
		}
	case PhaseHeld:
		if phase.Hold == nil {
			return nil, fmt.Errorf("%w: held phase lacks a hold", ErrConflict)
		}
	default:
		return nil, fmt.Errorf("%w: unknown phase status %q", ErrConflict, phase.Status)
	}
	if phase.Hold != nil && phase.Status != PhaseHeld {
		return nil, fmt.Errorf("%w: phase hold contradicts its status", ErrConflict)
	}
	if state.Revision > 0 {
		if phase.Plan.RunID != state.RunID || phase.Plan.Scripture != state.Scripture {
			return nil, fmt.Errorf("%w: phase installation differs", ErrConflict)
		}
		if len(phase.Plan.Requests) != len(state.Config.Residents) || len(phase.Plan.Roster) != len(state.Config.Residents) {
			return nil, fmt.Errorf("%w: phase omits a configured resident", ErrConflict)
		}
		seen := map[string]bool{}
		for index, request := range phase.Plan.Requests {
			if request.SelfID != state.Config.Residents[index].SelfID || request.RequestID == "" || phase.Plan.Roster[index] != request.RequestID || seen[request.RequestID] {
				return nil, fmt.Errorf("%w: phase roster differs from configured residents", ErrConflict)
			}
			seen[request.RequestID] = true
		}
	}
	// Preparing every request precedes every provider call. A shorter saved
	// prefix is lawful only while its records are still prepared; otherwise
	// filling the gap would repeat a possibly completed provider operation.
	if len(phase.Attempts) > len(phase.Plan.Requests) {
		return nil, fmt.Errorf("%w: extra recovered attempt", ErrConflict)
	}
	for index, record := range phase.Attempts {
		if !equalValue(record.Request, phase.Plan.Requests[index]) || record.RunID != phase.Plan.RunID || record.Scripture != phase.Plan.Scripture || record.ExpectedMoment != phase.Plan.ExpectedMoment {
			return nil, fmt.Errorf("%w: attempt differs from its ordered request", ErrConflict)
		}
		if len(phase.Attempts) < len(phase.Plan.Requests) && record.Phase != resident.PhasePrepared && phase.Status != PhaseHeld {
			return nil, fmt.Errorf("%w: progressed attempt has an incomplete prepared roster", ErrConflict)
		}
	}
	switch phase.Status {
	case PhaseProposalsReady, PhaseProcessing, PhaseMemory, PhaseComplete:
	default:
		return nil, nil
	}
	if len(phase.Attempts) != len(phase.Plan.Requests) || len(phase.Plan.Roster) != len(phase.Plan.Requests) {
		return nil, fmt.Errorf("%w: ready phase lacks its complete saved proposals", ErrConflict)
	}
	prayers := make([]spec.Prayer, 0, len(phase.Attempts))
	for index, record := range phase.Attempts {
		if record.Request.RequestID != phase.Plan.Roster[index] {
			return nil, fmt.Errorf("%w: ready phase lacks its complete saved proposals", ErrConflict)
		}
		prayer, err := decodeSavedPrayer(record.Proposal)
		if err != nil {
			return nil, fmt.Errorf("%w: ready phase lacks its complete saved proposals", ErrConflict)
		}
		prayers = append(prayers, prayer)
	}
	if phase.Status == PhaseProcessing {
		if err := ExactMembership(prayers, phase.Drained); err != nil {
			return nil, fmt.Errorf("%w: processing phase drained roster: %v", ErrConflict, err)
		}
	}
	return prayers, nil
}

func savedPrayers(phase PhaseRecord) ([]spec.Prayer, error) {
	if len(phase.Attempts) != len(phase.Plan.Requests) || len(phase.Plan.Roster) != len(phase.Plan.Requests) {
		return nil, ErrConflict
	}
	prayers := make([]spec.Prayer, 0, len(phase.Attempts))
	for index, record := range phase.Attempts {
		if record.Request.RequestID != phase.Plan.Roster[index] || !equalValue(record.Request, phase.Plan.Requests[index]) {
			return nil, ErrConflict
		}
		prayer, err := decodeSavedPrayer(record.Proposal)
		if err != nil {
			return nil, err
		}
		prayers = append(prayers, prayer)
	}
	return prayers, nil
}

func decodeSavedPrayer(proposal *spec.SubmissionEnvelope) (spec.Prayer, error) {
	if proposal == nil {
		return spec.Prayer{}, ErrConflict
	}
	var prayer spec.Prayer
	err := json.Unmarshal(proposal.Prayer, &prayer)
	return prayer, err
}
