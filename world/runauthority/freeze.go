package runauthority

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// ErrGenerationRefused is the cause of a fresh-cutoff conflict when the
// installed generation has been refused by the configured gate.
var ErrGenerationRefused = errors.New("run authority: birth generation refused")

type freezePlan struct {
	expect       bridge.FreezeExpect
	moment       spec.WorldMoment
	epoch        uint64
	prayers      []spec.Prayer
	commitments  []bridge.InputCommitment
	requirements map[string][]EffectRequirement
	dependencies []EffectRequirement
}

func (authority *Authority) Freeze(ctx context.Context, token bridge.Writer, ref bridge.RunRef, expect bridge.FreezeExpect) (bridge.Frozen, error) {
	raw, err := bridge.MarshalRequest(bridge.FreezeRequest{Run: ref, FreezeExpect: expect})
	if err != nil {
		return bridge.Frozen{}, err
	}
	entry, err := authority.lockedWriter(ctx, ref, token)
	if err != nil {
		return bridge.Frozen{}, err
	}
	defer entry.mu.Unlock()

	if expect.Policy != entry.manifest.Policy || expect.Generation != entry.manifest.Generation {
		return bridge.Frozen{}, fmt.Errorf("%w: freeze belongs to another policy or generation", bridge.ErrConflict)
	}
	control := &entry.control.state
	moment, _ := expect.Moment.Uint64()
	var plan freezePlan
	if runState(entry.ref, entry.clock, *control, entry.native.State()).Status == "authority-held" {
		return bridge.Frozen{}, heldUnknown(errors.New("native cutoff and authority control disagree"))
	}
	if control.freeze == nil {
		native := entry.native.State()
		head := anchor(native.Head)
		if head == nil || head.PrefixRoot != expect.PreviousRoot {
			return bridge.Frozen{}, &bridge.Refusal{Code: bridge.CodeStaleExpectedRoot}
		}
		next, err := entry.native.NextMoment()
		if errors.Is(err, kernel.ErrManagedMomentHeld) || errors.Is(err, kernel.ErrManagedMomentOpen) {
			return bridge.Frozen{}, heldUnknown(err)
		}
		if err != nil || uint64(next) != moment || moment > uint64(entry.clock.End) {
			return bridge.Frozen{}, errors.Join(fmt.Errorf("%w: freeze is for a different moment", bridge.ErrConflict), err)
		}
		selected := &storedFreeze{
			Moment: moment, Epoch: control.epoch, Expect: raw,
			Admitted: append([]string{}, control.byMoment[moment]...),
		}
		plan, err = entry.proof().parseFreeze(selected)
		if err != nil {
			return bridge.Frozen{}, err
		}
		if gate := authority.config.Generations; gate != nil {
			err := gate.CheckGeneration(ctx, ref, moment, entry.manifest.Generation)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return bridge.Frozen{}, ctxErr
			}
			if err != nil {
				return bridge.Frozen{}, &bridge.Refusal{Code: bridge.CodeConflict, Cause: errors.Join(ErrGenerationRefused, err)}
			}
		}
		if err := preflightFreeze(entry, plan); err != nil {
			return bridge.Frozen{}, err
		}
		if err := ctx.Err(); err != nil {
			return bridge.Frozen{}, err
		}
		if err := entry.control.append(controlRecord{Kind: "freeze-request", Freeze: selected}); err != nil {
			return bridge.Frozen{}, err
		}
	} else {
		plan, err = entry.proof().loadFreeze()
		if err != nil {
			return bridge.Frozen{}, err
		}
	}
	if plan.expect != expect {
		return bridge.Frozen{}, fmt.Errorf("%w: a different freeze request already owns this cutoff", bridge.ErrConflict)
	}
	if control.frozen != nil {
		if _, _, err := entry.proof().checkFrozen(bridge.Digest(control.frozen.BridgeID)); err != nil {
			return bridge.Frozen{}, err
		}
		return decodeFrozen(entry.ref, plan, *control.frozen)
	}
	return freezeSelected(ctx, entry, plan, false)
}

// preflightFreeze runs under entry.mu, before the cutoff acquires durable
// ownership. Only known capacity failures may take the journaled whole-batch
// release path. Other deterministic failures leave the same moment open.
func preflightFreeze(entry *run, plan freezePlan) error {
	preview, err := entry.native.PlanFreeze(plan.moment, plan.prayers)
	if err == nil {
		err = checkSettlementCapacity(entry, plan, preview.Refused)
	}
	switch {
	case err == nil, errors.Is(err, kernel.ErrManagedMomentCapacity):
		return nil
	case errors.Is(err, kernel.ErrManagedMomentHeld), errors.Is(err, kernel.ErrManagedMomentOpen):
		return heldUnknown(err)
	default:
		return &bridge.Refusal{Code: bridge.CodeConflict, Cause: err}
	}
}

// executeFreeze is the recovery path for an already durable request.
func executeFreeze(ctx context.Context, entry *run, plan freezePlan) (bridge.Frozen, error) {
	return freezeSelected(ctx, entry, plan, true)
}

func freezeSelected(ctx context.Context, entry *run, plan freezePlan, recovering bool) (bridge.Frozen, error) {
	// Once the freeze request is durable, cancellation or an uncertain native
	// transition leaves it addressable under the same expected cutoff.
	if err := ctx.Err(); err != nil {
		return bridge.Frozen{}, err
	}
	before := entry.native.State()
	if before.Open == nil {
		if err := verifyPendingPrior(entry, plan, before); err != nil {
			return bridge.Frozen{}, heldUnknown(err)
		}
	}
	native, err := entry.native.FreezeChecked(plan.moment, plan.prayers, func(refused []kernel.MomentRefusal) error {
		return checkSettlementCapacity(entry, plan, refused)
	})
	if errors.Is(err, kernel.ErrManagedMomentCapacity) {
		return bridge.Frozen{}, refuseFreezeCapacity(entry, plan, before, err)
	}
	if errors.Is(err, kernel.ErrManagedMomentEmpty) {
		if !recovering {
			return bridge.Frozen{}, heldUnknown(fmt.Errorf("pending empty request requires recovery: %w", err))
		}
		if cause := closeEmptyFreeze(entry, plan, before, native); cause != nil {
			return bridge.Frozen{}, heldUnknown(cause)
		}
		return bridge.Frozen{}, &bridge.Refusal{Code: bridge.CodeConflict, Cause: err}
	}
	if err != nil {
		return bridge.Frozen{}, errors.Join(bridge.ErrUnknownOutcome, err)
	}
	return persistFrozen(entry, plan, native)
}

func refuseFreezeCapacity(entry *run, plan freezePlan, before kernel.ManagedMomentState, capacity error) error {
	after := entry.native.State()
	if before.Open != nil || before.Started || before.Head != after.Head {
		return heldUnknown(capacity)
	}
	if err := verifyPendingPrior(entry, plan, after); err != nil {
		return heldUnknown(err)
	}
	if err := appendFreezeDisposition(entry, "verified-capacity", *anchor(after.Head), nil); err != nil {
		return heldUnknown(err)
	}
	return &bridge.Refusal{Code: bridge.CodeConflict, Cause: capacity}
}

func verifyPendingPrior(entry *run, plan freezePlan, state kernel.ManagedMomentState) error {
	head := anchor(state.Head)
	if state.Open != nil || state.Started || head == nil || head.PrefixRoot != plan.expect.PreviousRoot {
		return errors.New("pending freeze does not bind an unopened native prior")
	}
	next, err := entry.native.NextMoment()
	if err != nil || next != plan.moment {
		return errors.Join(errors.New("pending freeze does not bind the current moment"), err)
	}
	return entry.proof().verifyNativeAnchor(head)
}

func (proof runProof) loadFreeze() (freezePlan, error) {
	record := proof.control.freeze
	if record == nil {
		return freezePlan{}, fmt.Errorf("%w: there is no selected freeze request", bridge.ErrConflict)
	}
	return proof.parseFreeze(record)
}

func (proof runProof) parseFreeze(record *storedFreeze) (freezePlan, error) {
	control := proof.control
	value, err := bridge.UnmarshalRequest(record.Expect)
	if err != nil {
		return freezePlan{}, errors.Join(errControlAmbiguous, err)
	}
	request, ok := value.(bridge.FreezeRequest)
	if !ok || request.Run != proof.ref || bridge.NewCounter(record.Moment) != request.Moment ||
		request.Policy != proof.manifest.Policy || request.Generation != proof.manifest.Generation {
		return freezePlan{}, errControlAmbiguous
	}
	plan := freezePlan{
		expect: request.FreezeExpect, moment: spec.WorldMoment(record.Moment), epoch: record.Epoch,
		requirements: make(map[string][]EffectRequirement),
	}
	for _, id := range record.Admitted {
		item, exists := control.admissions[id]
		if !exists || !item.Eligible || item.Moment != record.Moment {
			return freezePlan{}, errControlAmbiguous
		}
		value, err := decodeAdmission(item, proof.ref)
		if err != nil {
			return freezePlan{}, err
		}
		plan.prayers = append(plan.prayers, *value.Prayer)
		plan.commitments = append(plan.commitments, bridge.InputCommitment{IntentID: id, RequestDigest: value.Receipt.RequestDigest})
		if len(value.Dependencies) != 0 {
			plan.requirements[id] = value.Dependencies
		}
	}
	slices.SortFunc(plan.prayers, func(left, right spec.Prayer) int {
		if left.IntentID < right.IntentID {
			return -1
		}
		if left.IntentID > right.IntentID {
			return 1
		}
		return 0
	})
	return plan, nil
}

func checkSettlementCapacity(entry *run, plan freezePlan, refused []kernel.MomentRefusal) error {
	ref, err := json.Marshal(entry.ref)
	if err != nil {
		return err
	}
	// A grant needs at most 600 bytes with two copies of its
	// maximum-width anchor and the fixed-width generated intent ID. A
	// driver's single anchor fits in 240 bytes, and an observed effect
	// with two SHA-256 digests fits in 224, including array separators.
	// Base fields reserve 4096 bytes plus the exact escaped RunRef length.
	// All submitted intents need a verdict. Only eligible inputs can
	// require an observed effect.
	available := maxControlRecord - 4096 - len(ref)
	if available < 0 {
		return fmt.Errorf("%w: run identity exceeds the settlement control record budget", kernel.ErrManagedMomentCapacity)
	}
	remaining := available - (len(plan.prayers)*600 + entry.driverCount*240)
	rejected := make(map[string]bool, len(refused))
	for _, refusal := range refused {
		rejected[string(refusal.IntentID)] = true
	}
	for id, requirements := range plan.requirements {
		if !rejected[id] {
			remaining -= len(requirements) * 224
		}
	}
	if remaining < 0 {
		return fmt.Errorf("%w: projected authority settlement exceeds the control record budget", kernel.ErrManagedMomentCapacity)
	}
	return nil
}

func verifyPlanInputs(plan freezePlan, native kernel.FrozenMoment) error {
	prior := anchor(native.Prior)
	if prior == nil || prior.PrefixRoot != plan.expect.PreviousRoot || native.Moment != plan.moment ||
		len(native.Inputs) != len(plan.prayers) || len(native.Drivers) != len(native.DriverIDs) {
		return fmt.Errorf("%w: native cutoff differs from selected authority inputs", bridge.ErrUnknownOutcome)
	}
	for i, prayer := range native.Inputs {
		expected, err := spec.CanonicalDigest(plan.prayers[i])
		if err != nil {
			return err
		}
		actual, err := spec.CanonicalDigest(prayer)
		if err != nil || actual != expected {
			return errors.Join(bridge.ErrUnknownOutcome, err)
		}
	}
	return nil
}

func closeEmptyFreeze(entry *run, plan freezePlan, before kernel.ManagedMomentState, empty kernel.FrozenMoment) error {
	after := entry.native.State()
	if before.Open != nil || before.Started || after.Open != nil || after.Started ||
		before.Head != after.Head || empty.Prior != after.Head || empty.ID != "" ||
		len(empty.Drivers) != 0 || len(empty.Refused) != len(plan.prayers) {
		return errors.New("native empty result does not prove an unchanged plan boundary")
	}
	next, err := entry.native.NextMoment()
	if err != nil || next != plan.moment {
		return errors.Join(errors.New("native empty result did not preserve the moment"), err)
	}
	if err := verifyPlanInputs(plan, empty); err != nil {
		return err
	}
	prior := anchor(empty.Prior)
	if err := entry.proof().verifyNativeAnchor(prior); err != nil {
		return err
	}
	return appendFreezeDisposition(entry, "verified-empty", *prior, empty.Refused)
}

func appendFreezeDisposition(entry *run, kind string, prior bridge.Anchor, refused []kernel.MomentRefusal) error {
	seal, err := spec.CanonicalDigest(entry.control.state.freeze)
	if err != nil {
		return err
	}
	return entry.control.append(controlRecord{Kind: kind, Disposition: &storedFreezeDisposition{
		Request: seal, Prior: prior, Refused: append([]kernel.MomentRefusal{}, refused...),
	}})
}

func buildFrozen(ref bridge.RunRef, plan freezePlan, native kernel.FrozenMoment) (bridge.Frozen, error) {
	if err := verifyPlanInputs(plan, native); err != nil {
		return bridge.Frozen{}, err
	}
	drivers := make([]bridge.DriverCommitment, len(native.Drivers))
	for i, prayer := range native.Drivers {
		digest, err := spec.CanonicalDigest(prayer)
		if err != nil {
			return bridge.Frozen{}, err
		}
		drivers[i] = bridge.DriverCommitment{DriverID: native.DriverIDs[i], SubmissionDigest: bridge.Digest(digest)}
	}
	inputs, err := bridge.InputSetDigest(plan.commitments)
	if err != nil {
		return bridge.Frozen{}, err
	}
	driverDigest, err := bridge.DriverPlanDigest(drivers)
	if err != nil {
		return bridge.Frozen{}, err
	}
	frozen := bridge.Frozen{
		Run: ref, Moment: plan.expect.Moment, Epoch: bridge.NewCounter(plan.epoch), PreviousRoot: plan.expect.PreviousRoot,
		InputDigest: inputs, DriverPlanDigest: driverDigest,
	}
	frozen.ID, err = bridge.FrozenOpenDigest(frozen, plan.expect)
	return frozen, err
}

func persistFrozen(entry *run, plan freezePlan, native kernel.FrozenMoment) (bridge.Frozen, error) {
	frozen, err := buildFrozen(entry.ref, plan, native)
	if err != nil {
		return bridge.Frozen{}, err
	}
	data, err := json.Marshal(frozen)
	if err != nil {
		return bridge.Frozen{}, err
	}
	if err := bridge.Digest(native.ID).Validate(); err != nil {
		return bridge.Frozen{}, errors.Join(bridge.ErrUnknownOutcome, err)
	}
	err = entry.control.append(controlRecord{Kind: "frozen", Frozen: &storedFrozen{
		NativeID: string(native.ID), BridgeID: string(frozen.ID), Data: data, Refused: refusedIDs(native),
	}})
	if err != nil {
		return bridge.Frozen{}, err
	}
	return frozen, nil
}

func refusedIDs(native kernel.FrozenMoment) []string {
	result := make([]string, 0, len(native.Refused))
	for _, refusal := range native.Refused {
		result = append(result, string(refusal.IntentID))
	}
	slices.Sort(result)
	return result
}

func decodeFrozen(ref bridge.RunRef, plan freezePlan, stored storedFrozen) (bridge.Frozen, error) {
	var value bridge.Frozen
	if err := json.Unmarshal(stored.Data, &value); err != nil {
		return value, errors.Join(errControlAmbiguous, err)
	}
	expected, digestErr := bridge.FrozenOpenDigest(value, plan.expect)
	inputs, inputsErr := bridge.InputSetDigest(plan.commitments)
	if digestErr != nil || inputsErr != nil || expected != value.ID || value.InputDigest != inputs || value.Run != ref ||
		value.Epoch != bridge.NewCounter(plan.epoch) || string(value.ID) != stored.BridgeID || bridge.Digest(stored.NativeID).Validate() != nil {
		return value, errControlAmbiguous
	}
	return value, nil
}

func (proof runProof) checkFrozen(id bridge.Digest) (freezePlan, spec.Hash, error) {
	record := proof.control.frozen
	if record == nil || record.BridgeID != string(id) {
		return freezePlan{}, "", fmt.Errorf("%w: frozen ID does not name the current cutoff", bridge.ErrConflict)
	}
	plan, err := proof.loadFreeze()
	if err != nil {
		return freezePlan{}, "", err
	}
	if _, err := decodeFrozen(proof.ref, plan, *record); err != nil {
		return freezePlan{}, "", err
	}
	state := proof.native.State()
	switch {
	case state.Open != nil && string(state.Open.ID) == record.NativeID:
		native, err := buildFrozen(proof.ref, plan, *state.Open)
		if err != nil || native.ID != id || !slices.Equal(record.Refused, refusedIDs(*state.Open)) {
			return freezePlan{}, "", errors.Join(bridge.ErrUnknownOutcome, err)
		}
	case state.Latest != nil && string(state.Latest.ID) == record.NativeID:
		// Native settlement may be durable before the authority cut is. The
		// retained outcomes must agree with which inputs were refused.
		if _, err := settledIntents(plan, record.Refused, state.Latest.Outcomes); err != nil {
			return freezePlan{}, "", heldUnknown(err)
		}
	default:
		return freezePlan{}, "", fmt.Errorf("%w: native log cannot establish the selected frozen ID", bridge.ErrUnknownOutcome)
	}
	for id, required := range plan.requirements {
		if _, refused := slices.BinarySearch(record.Refused, id); !refused {
			plan.dependencies = append(plan.dependencies, required...)
		}
	}
	plan.dependencies, err = normalizeDependencies(plan.dependencies)
	return plan, spec.Hash(record.NativeID), err
}

func anchor(value chronos.PrefixAnchor) *bridge.Anchor {
	result := bridge.Anchor{
		PrefixRoot: bridge.Digest(value.PrefixRoot), Position: bridge.NewCounter(uint64(value.Position)),
		PayloadDigest: bridge.Digest(value.PayloadDigest),
	}
	if result.Validate() != nil {
		return nil
	}
	return &result
}
