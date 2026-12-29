package supervision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/pprof"
	"runtime/trace"
	"slices"
	"time"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/diagnostics"
	"github.com/origin-realm/origin/proto/spec"
)

func (host *Host) requests(plan PhasePlan) ([]resident.Request, error) {
	if plan.GrantID != "" && contentPhaseConfigured(host.state.Config, plan.PhaseID) {
		return nil, fmt.Errorf("%w: grant covers configured content phase %q", ErrConflict, plan.PhaseID)
	}
	work, err := workForPlan(host.state, plan)
	if err != nil {
		return nil, err
	}
	requests := make([]resident.Request, 0, len(work))
	// Both phase operations hold the Host lock across this planning call.
	// The view is discarded before any save, provider entry or next request.
	var memory *planningMemoryRead
	if len(work) > 1 && host.usesOwnFileStore() && host.declaration.Observation.MemoryPolicy.Remembers() {
		memory = &planningMemoryRead{state: host.state}
	}
	for _, member := range work {
		eligibility, err := host.eligibility(member.SelfID, member.Limits)
		if err != nil {
			return nil, err
		}
		if err := workStandingMatches(host.state, plan, len(requests), eligibility); err != nil {
			return nil, err
		}
		var instruction string
		if memory == nil {
			instruction, err = host.instructionForWork(member.Task, eligibility)
		} else {
			selection, selectionErr := memory.selectMemory(eligibility)
			if selectionErr != nil {
				return nil, selectionErr
			}
			instruction, err = host.assembleWorkInstruction(member.Task, selection)
		}
		if err != nil {
			return nil, err
		}
		identity := fmt.Sprintf("%s-member-%d", plan.PhaseID, len(requests)+1)
		if member.Content != nil && plan.PhaseID == member.ContentPhase {
			requests = append(requests, resident.Request{RequestID: identity, PrayerID: spec.PrayerID("prayer." + identity), SelfID: member.SelfID, IncarnationID: eligibility.IncarnationID, MindEpochID: eligibility.MindEpochID, Instruction: instruction, Choices: []resident.Choice{}, Content: owned(member.Content)})
			continue
		}
		choices := owned(member.Choices)
		var parents []spec.EventID
		if menu := member.Programs; menu != nil && menu.Phase == plan.PhaseID {
			moment, delivery, err := resident.LatestDelivery(host.runtime, resident.Request{
				SelfID: member.SelfID, IncarnationID: eligibility.IncarnationID, MindEpochID: eligibility.MindEpochID,
			})
			if err != nil || moment != plan.ExpectedMoment {
				return nil, fmt.Errorf("%w: current program delivery", ErrConflict)
			}
			choices, err = menu.bind(delivery.Percept, moment)
			if err != nil {
				return nil, err
			}
			parents = []spec.EventID{delivery.Percept.DeliveryEventID}
		}
		for index := range choices {
			if len(choices[index].Targets) == 0 {
				choices[index].Targets = nil
			}
		}
		requests = append(requests, resident.Request{RequestID: identity, PrayerID: spec.PrayerID("prayer." + identity), SelfID: member.SelfID, IncarnationID: eligibility.IncarnationID, MindEpochID: eligibility.MindEpochID, Instruction: instruction, Choices: choices, CausalParents: parents})
	}
	return requests, nil
}

// RunPhase advances one fixed roster or resumes its saved pre-effect work.
// Arrival order controls only queue arrival. All authoritative ordering remains
// the kernel's. Missing providers are allowed for already saved proposals.
func (host *Host) RunPhase(ctx context.Context, providers map[spec.SelfID]oracle.Oracle, arrival []spec.SelfID) (phaseResult PhaseRecord, phaseError error) {
	if ctx == nil {
		return PhaseRecord{}, ErrInvalid
	}
	if !host.lockPhase() {
		return PhaseRecord{}, ErrHeld
	}
	defer host.phaseMutex.Unlock()
	host.mutex.Lock()
	defer host.mutex.Unlock()
	phaseStarted := time.Now()
	phaseCompleted := false
	defer func() { host.measured(diagnostics.OperationPhase, phaseStarted, !phaseCompleted || phaseError != nil) }()
	if host.telemetry.Load() != nil {
		previousContext := ctx
		ctx = pprof.WithLabels(ctx, pprof.Labels("origin.run", string(host.state.RunID), "origin.operation", "phase"))
		pprof.SetGoroutineLabels(ctx)
		defer pprof.SetGoroutineLabels(previousContext)
		region := trace.StartRegion(ctx, "supervision.phase")
		defer region.End()
	}
	if err := host.checkPhase(ctx); err != nil {
		return PhaseRecord{}, err
	}
	index, err := host.planPhase()
	if err != nil {
		return PhaseRecord{}, err
	}
	phase := host.state.Phases[index]
	fail := func(err error) (PhaseRecord, error) { return owned(host.state.Phases[index]), err }
	if phase.Hold != nil {
		return fail(ErrHeld)
	}
	if phase.Completion != nil {
		if err := host.finishMemory(); err != nil {
			return fail(err)
		}
		phaseResult = owned(host.state.Phases[index])
		phaseCompleted = true
		return phaseResult, nil
	}
	requests, kind, err := host.frozenRequests(phase)
	if err != nil {
		return fail(host.hold(index, kind, err))
	}
	order, err := arrivalOrder(requests, arrival)
	if err != nil {
		return fail(err)
	}
	attempts, err := host.prepareAttempts(index, requests)
	if err != nil {
		return fail(host.hold(index, HoldConflict, err))
	}
	// All eligibility and saved uncertainty checks precede every provider call.
	for _, attempt := range attempts {
		record := attempt.Snapshot()
		if record.Phase == resident.PhaseProviderStarted {
			return fail(host.hold(index, HoldProviderUnknown, resident.ErrUnknown))
		}
		if record.Phase == resident.PhaseStopped {
			return fail(host.hold(index, HoldConflict, resident.ErrStopped))
		}
		if record.Phase == resident.PhasePrepared && providers[record.Request.SelfID] == nil {
			return fail(fmt.Errorf("%w: provider missing for %s", ErrInvalid, record.Request.SelfID))
		}
	}
	for _, attempt := range attempts {
		record := attempt.Snapshot()
		if record.Phase == resident.PhasePrepared {
			if err := host.advisoryBoundary(ctx, phase.Plan.PhaseID, record); err != nil {
				if _, cancelled := err.(advisoryBoundaryCancellation); cancelled {
					return fail(err)
				}
				return fail(host.hold(index, HoldAdvisoryUnknown, err))
			}
			provider := providers[record.Request.SelfID]
			if services := host.services.Load(); services != nil {
				provider = serviceProvider{Oracle: provider, services: services, identity: identityFor(phase.Plan.PhaseID, record)}
			}
			providerStarted := time.Now()
			if _, err := attempt.Propose(ctx, provider); err != nil {
				host.measuredAttempt(diagnostics.OperationProvider, phase.Plan.PhaseID, record, providerStarted, true)
				return fail(host.hold(index, HoldProviderUnknown, err))
			}
			host.measuredAttempt(diagnostics.OperationProvider, phase.Plan.PhaseID, record, providerStarted, false)
		}
	}
	next := host.state.Phases[index]
	next.Status = PhaseProposalsReady
	if err := host.savePhase(index, next, "proposals-saved"); err != nil {
		return fail(err)
	}
	// This fresh queue is created only while holding lifetime installation
	// custody and after proving the entire authoritative prehistory unchanged.
	if !host.noEffect(host.state.Phases[index]) {
		return fail(host.hold(index, HoldEffectUnknown, ErrUnknown))
	}
	channel := kernel.NewSubmissionChannelWithSavedProposals(host.runtime, host.savedSubmission)
	for _, position := range order {
		record := attempts[position].Snapshot()
		if record.Phase == resident.PhaseProposed {
			if _, err := attempts[position].Submit(ctx, channel); err != nil {
				return fail(host.hold(index, HoldEffectUnknown, err))
			}
		} else if record.Phase == resident.PhaseSubmissionStarted || record.Phase == resident.PhaseSubmitted {
			if !host.noEffect(host.state.Phases[index]) || record.Proposal == nil {
				return fail(host.hold(index, HoldEffectUnknown, ErrUnknown))
			}
			answer, err := channel.Submit(*record.Proposal)
			if err != nil || answer.State != "pending" || answer.PrayerID != record.Request.PrayerID {
				return fail(host.hold(index, HoldEffectUnknown, errors.Join(ErrUnknown, err)))
			}
		} else {
			return fail(host.hold(index, HoldConflict, ErrConflict))
		}
	}
	expected, err := savedPrayers(host.state.Phases[index])
	if err != nil {
		return fail(host.hold(index, HoldConflict, err))
	}
	drained := channel.Drain(phase.Plan.ExpectedMoment)
	if err := ExactMembership(expected, drained); err != nil {
		return fail(host.hold(index, HoldConflict, err))
	}
	next = host.state.Phases[index]
	next.Drained = drained
	next.Status = PhaseProcessing
	if err := host.savePhase(index, next, "phase-processing"); err != nil {
		return fail(err)
	}
	if !host.noEffect(host.state.Phases[index]) {
		return fail(host.hold(index, HoldEffectUnknown, ErrUnknown))
	}
	finishService, err := host.beginServiceEffect("phase", phase.Plan.PhaseID)
	if err != nil {
		return fail(host.hold(index, HoldOwnership, err))
	}
	defer func() {
		// Named errors remain nil while an Observer panic unwinds. Only a normal
		// completed return acknowledges the whole world-and-memory operation.
		if !phaseCompleted && phaseError == nil {
			phaseError = ErrUnknown
		}
		phaseError = finishService(phaseError)
	}()
	worldStarted := time.Now()
	result, err := host.runtime.ProcessMoment(phase.Plan.ExpectedMoment, drained)
	host.measured(diagnostics.OperationWorld, worldStarted, err != nil)
	if err != nil {
		return fail(host.hold(index, HoldPartial, err))
	}
	if host.observer != nil {
		host.observer("phase-effect-returned")
	}
	completion, err := completeRuntimePhase(phase.Plan, drained, result, host.runtime)
	if err != nil {
		return fail(host.hold(index, HoldEffectUnknown, err))
	}
	next = host.state.Phases[index]
	next.Completion = completion
	next.Status = PhaseMemory
	if err := host.savePhase(index, next, "phase-acknowledged"); err != nil {
		return fail(err)
	}
	if err := host.finishMemory(); err != nil {
		return fail(err)
	}
	phaseResult = owned(host.state.Phases[index])
	phaseCompleted = true
	return phaseResult, nil
}

// The operations record owns the proposal and its queue evidence. After an
// interrupted submission the saved drain can prove acceptance without a receipt.
func (host *Host) savedSubmission(requestID string) (*spec.SubmissionEnvelope, bool) {
	for index := len(host.state.Phases) - 1; index >= 0; index-- {
		phase := &host.state.Phases[index]
		for _, attempt := range phase.Attempts {
			if attempt.Request.RequestID != requestID {
				continue
			}
			if attempt.Phase == resident.PhaseSubmitted && attempt.Receipt != nil {
				return attempt.Proposal, true
			}
			for _, prayer := range phase.Drained {
				if prayer.IntentID == attempt.Request.PrayerID {
					return attempt.Proposal, true
				}
			}
			return attempt.Proposal, false
		}
	}
	return nil, false
}

// preparePhase checkpoints the requested roster under the same custody and
// rules as RunPhase, but has no path that can enter an effect.
func (host *Host) preparePhase(ctx context.Context, ordinal int) (PhaseRecord, error) {
	if !host.lockPhase() {
		return PhaseRecord{}, ErrHeld
	}
	defer host.phaseMutex.Unlock()
	host.mutex.Lock()
	defer host.mutex.Unlock()

	if err := host.checkPhase(ctx); err != nil {
		return PhaseRecord{}, err
	}
	count := len(host.state.Phases)
	switch {
	case count > 0 && ordinal == count && host.state.Phases[count-1].Status != PhaseComplete:
		phase := host.state.Phases[count-1]
		switch phase.Status {
		case PhasePlanning, PhasePrepared, PhaseProposing, PhaseProposalsReady:
			// These statuses can carry the existing pre-submission attempts.
		default:
			return PhaseRecord{}, fmt.Errorf("%w: phase %s is already %s", ErrHeld, phase.Plan.PhaseID, phase.Status)
		}
		for _, record := range phase.Attempts {
			switch record.Phase {
			case resident.PhasePrepared, resident.PhaseProposed:
			case resident.PhaseProviderStarted:
				return PhaseRecord{}, errors.Join(ErrHeld, resident.ErrUnknown)
			case resident.PhaseStopped:
				return PhaseRecord{}, errors.Join(ErrHeld, resident.ErrStopped)
			default:
				return PhaseRecord{}, fmt.Errorf("%w: attempt %s is already %s", ErrHeld, record.Request.RequestID, record.Phase)
			}
		}
	case ordinal == count+1 && (count == 0 || host.state.Phases[count-1].Status == PhaseComplete):
		// A new plan is permitted only for the explicitly requested next ordinal.
	default:
		return PhaseRecord{}, fmt.Errorf("%w: phase %d is not the current open phase or its authorized successor", ErrConflict, ordinal)
	}

	index, err := host.planPhase()
	if err != nil {
		return PhaseRecord{}, err
	}
	requests, _, err := host.frozenRequests(host.state.Phases[index])
	if err != nil {
		return PhaseRecord{}, err
	}
	if _, err := host.prepareAttempts(index, requests); err != nil {
		return PhaseRecord{}, err
	}
	return owned(host.state.Phases[index]), nil
}

func (host *Host) lockPhase() bool {
	if host.services.Load() != nil {
		return host.phaseMutex.TryLock()
	}
	host.phaseMutex.Lock()
	return true
}

// checkPhase runs before planning or restoring a phase with both locks held.
func (host *Host) checkPhase(ctx context.Context) error {
	if err := host.check(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if services := host.services.Load(); services != nil {
		status := services.snapshot()
		if status.Revoked || status.Pending > 0 {
			return ErrHeld
		}
	}
	validationStarted := time.Now()
	if err := completedInstallationHistory(host.state, host.runtime.History()); err != nil {
		return err
	}
	host.measured(diagnostics.OperationValidation, validationStarted, false)
	return nil
}

// planPhase reuses the open plan or persists the next authorized one. Both
// callers hold the phase and Host locks; neither can split the roster.
func (host *Host) planPhase() (int, error) {
	index := len(host.state.Phases) - 1
	if index < 0 || host.state.Phases[index].Status == PhaseComplete {
		if len(host.state.Phases) >= host.state.Config.PhaseLimit {
			return 0, fmt.Errorf("%w: configured phase budget exhausted", ErrHeld)
		}
		moment, err := host.runtime.NextMoment()
		if err != nil {
			return 0, err
		}
		identity := fmt.Sprintf("phase-%04d", len(host.state.Phases)+1)
		mark := host.historyMarkLocked()
		plan := PhasePlan{PhaseID: identity, RunID: host.state.RunID, Scripture: host.state.Scripture, ExpectedMoment: moment, PreHistoryCount: mark.Count, PreHistoryDigest: mark.Digest, Roster: []string{}}
		if err := bindWorkPlan(host.state, &plan); err != nil {
			return 0, err
		}
		requests, err := host.requests(plan)
		if err != nil {
			return 0, err
		}
		plan.Requests = requests
		for _, request := range requests {
			plan.Roster = append(plan.Roster, request.RequestID)
		}
		plan.PlanDigest = planSeal(plan)
		next := PhaseRecord{Plan: plan, Status: PhasePlanning, Attempts: []resident.Record{}}
		if err := host.savePhase(index+1, next, "phase-planned"); err != nil {
			return 0, err
		}
		index++
	}
	return index, nil
}

func (host *Host) frozenRequests(phase PhaseRecord) ([]resident.Request, HoldKind, error) {
	moment, err := host.runtime.NextMoment()
	if err != nil || moment != phase.Plan.ExpectedMoment {
		return nil, HoldStale, errors.Join(resident.ErrStaleMoment, err)
	}
	requests, err := host.requests(phase.Plan)
	if err != nil || !equalValue(requests, phase.Plan.Requests) {
		return nil, HoldMemory, fmt.Errorf("%w: frozen cognition no longer has the same eligibility: %v", ErrConflict, err)
	}
	return requests, "", nil
}

func (host *Host) prepareAttempts(index int, requests []resident.Request) ([]*resident.Attempt, error) {
	phase := host.state.Phases[index]
	var err error
	attempts := make([]*resident.Attempt, len(requests))
	for position, request := range requests {
		save := host.attemptCheckpoint(index, position)
		if position < len(phase.Attempts) {
			record := phase.Attempts[position]
			attempts[position], err = resident.Restore(host.runtime, record, save)
			if err == nil {
				_, latest, readErr := resident.LatestDelivery(host.runtime, request)
				if readErr != nil || resident.CheckRecordedPercept(record, latest.Percept) != nil {
					err = fmt.Errorf("%w: latest percept changed", ErrConflict)
				}
			}
		} else {
			attempts[position], err = resident.New(host.runtime, request, save)
		}
		if err != nil {
			return nil, err
		}
	}
	return attempts, nil
}

func (host *Host) noEffect(phase PhaseRecord) bool {
	if host.check() != nil {
		return false
	}
	mark := host.historyMarkLocked()
	moment, err := host.runtime.NextMoment()
	return err == nil && moment == phase.Plan.ExpectedMoment && mark.Count == phase.Plan.PreHistoryCount && mark.Digest == phase.Plan.PreHistoryDigest
}

// A phase edit starts from a published state. New data still needs its
// ordinary typed JSON round trip before it reaches the store.
func (host *Host) phaseEdit() State {
	if host.usesOwnFileStore() {
		return copyCheckpoint(host.state)
	}
	return ownState(host.state)
}

// savePhase changes exactly one row of the locked Host's current checkpoint.
// Callers may pass borrowed fields, but must not edit those fields in place.
func (host *Host) savePhase(index int, phase PhaseRecord, label string) error {
	next := host.state
	rowOnly := host.usesOwnFileStore() && next.WorkAuthority == nil
	if rowOnly {
		// Only this slice is edited before the save detaches the whole state.
		next.Phases = slices.Clone(next.Phases)
	} else {
		next = host.phaseEdit()
	}
	if index == len(next.Phases) {
		next.Phases = append(next.Phases, phase)
	} else {
		next.Phases[index] = phase
	}
	if !rowOnly {
		return host.save(next, label)
	}
	return host.saveWithCopy(next, label, func(state State) State {
		// Decode the replacement at State depth. A failed probe must use
		// the full State, including its original error type and offset.
		probe := State{Phases: []PhaseRecord{state.Phases[index]}}
		raw, err := json.Marshal(probe)
		if err == nil {
			var normalized State
			if err := json.Unmarshal(raw, &normalized); err == nil {
				state.Phases[index] = normalized.Phases[0]
				return copyCheckpoint(state)
			}
		}
		return ownState(state)
	})
}

func (host *Host) attemptCheckpoint(phaseIndex, position int) resident.Checkpoint {
	save := func(expected uint64, record resident.Record) error {
		// The State, its phase list, the phase and the attempt list sit above.
		saved, err := readableCopy(owned[resident.Record], record, fmt.Sprintf("phases[%d].attempts[%d]", phaseIndex, position), 4)
		if err != nil {
			return err
		}
		next := host.state
		if host.usesOwnFileStore() && next.WorkAuthority == nil {
			// The replacement record is already owned. Copy only the
			// slices we write before saveWithCopy detaches the rest.
			next.Phases = slices.Clone(next.Phases)
			next.Phases[phaseIndex].Attempts = slices.Clone(next.Phases[phaseIndex].Attempts)
		} else {
			next = host.phaseEdit()
		}
		phase := &next.Phases[phaseIndex]
		if !equalValue(record.Request, phase.Plan.Requests[position]) || record.ExpectedMoment != phase.Plan.ExpectedMoment {
			return ErrConflict
		}
		if position == len(phase.Attempts) && expected == 0 {
			phase.Attempts = append(phase.Attempts, saved)
		} else {
			if position >= len(phase.Attempts) || phase.Attempts[position].Revision != expected || record.Revision != expected+1 {
				return ErrConflict
			}
			phase.Attempts[position] = saved
		}
		label := "attempt-" + string(record.Phase)
		if host.usesOwnFileStore() {
			return host.saveWithCopy(next, label, func(state State) State {
				// Only this record changed. owned normalized it on its own,
				// but the JSON reader counts the enclosing containers too.
				// Keep that exact path; siblings do not affect nesting.
				attempts := state.Phases[phaseIndex].Attempts[position : position+1]
				probe := State{Phases: []PhaseRecord{{Attempts: attempts}}}
				if raw, err := json.Marshal(probe); err != nil || !json.Valid(raw) {
					return ownState(state) // preserve the original failure and offset
				}
				return copyCheckpoint(state)
			})
		}
		return host.save(next, label)
	}
	return func(expected uint64, record resident.Record) error {
		err := save(expected, record)
		if errors.Is(err, errTooDeep) {
			// Stop here so that the hold path appends nothing either.
			host.failed = errors.Join(ErrHeld, err)
			return host.failed
		}
		return err
	}
}

func (host *Host) hold(index int, kind HoldKind, cause error) error {
	if host.failed != nil {
		return host.failed
	}
	mark := host.historyMarkLocked()
	next := host.state.Phases[index]
	next.Status = PhaseHeld
	next.Hold = &Hold{Kind: kind, Reason: cause.Error(), KnownHistoryCount: mark.Count, KnownLastEventID: mark.LastEventID}
	err := host.savePhase(index, next, "phase-held")
	host.failed = errors.Join(ErrHeld, cause, err)
	return host.failed
}

func arrivalOrder(requests []resident.Request, arrival []spec.SelfID) ([]int, error) {
	if len(arrival) == 0 {
		for _, request := range requests {
			arrival = append(arrival, request.SelfID)
		}
	}
	if len(arrival) != len(requests) {
		return nil, ErrConflict
	}
	indices := map[spec.SelfID]int{}
	for index, request := range requests {
		indices[request.SelfID] = index
	}
	order := []int{}
	for _, self := range arrival {
		position, ok := indices[self]
		if !ok {
			return nil, ErrConflict
		}
		order = append(order, position)
		delete(indices, self)
	}
	return order, nil
}
