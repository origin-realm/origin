package runauthority

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

type admissionRecord struct {
	Receipt      bridge.AdmissionReceipt `json:"receipt"`
	Prayer       *spec.Prayer            `json:"prayer"`
	Dependencies []EffectRequirement     `json:"dependencies"`
}

func (authority *Authority) Admit(ctx context.Context, auth bridge.Auth, input bridge.Admission) (bridge.AdmissionReceipt, error) {
	input, err := bridge.NormalizeAdmission(input)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	principal, err := authority.principal(ctx, auth, PermitAdmit, input.Run)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	digest, err := bridge.AdmissionDigest(principal, input)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	id := admissionIdentity(input.Run, principal, input.Key)
	entry, err := authority.writableEntry(input.Run)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if err := authority.openEntry(ctx, entry, nil, nil); err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	control := &entry.control.state
	if previous, known := control.admissions[id]; known {
		record, err := decodeAdmission(previous, input.Run)
		if err != nil {
			return bridge.AdmissionReceipt{}, err
		}
		if record.Receipt.RequestDigest != digest {
			return bridge.AdmissionReceipt{}, &bridge.Refusal{Code: bridge.CodeIdempotencyKeyConflict}
		}
		return entry.proof().currentAdmission(previous, record.Receipt)
	}

	moment, _ := input.Target.Uint64()
	receipt := bridge.AdmissionReceipt{
		ID: id, Status: bridge.AdmissionRefused, Run: input.Run, Target: input.Target, RequestDigest: digest,
	}
	record := admissionRecord{Receipt: receipt, Dependencies: []EffectRequirement{}}
	current := runState(entry.ref, entry.clock, *control, entry.native.State())
	if current.Status == "authority-held" || current.Status == "freeze-pending" {
		return bridge.AdmissionReceipt{}, heldUnknown(errors.New("native cutoff and authority control are not joined"))
	}
	eligible := current.NextUnfrozen != nil && moment <= uint64(entry.clock.End)
	if eligible {
		next, _ := current.NextUnfrozen.Uint64()
		eligible = moment >= next
	}
	charge, err := control.prepareAdmissionCharge(principal, input, eligible)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	if eligible {
		plan, err := authority.config.PlanPrayer(ctx, principal, input)
		if err != nil {
			return bridge.AdmissionReceipt{}, err
		}
		if err := ctx.Err(); err != nil {
			return bridge.AdmissionReceipt{}, err
		}
		prayer := plan.Prayer
		prayer.IntentID = spec.PrayerID(id)
		prayer.RunID = spec.RunID(input.Run.RunID)
		prayer.RequestedAt = spec.WorldMoment(moment)
		prayer.VerbID = spec.VerbID(input.Verb)
		if prayer.Origin != spec.OriginResidentWill && prayer.Origin != spec.OriginBoundary {
			return bridge.AdmissionReceipt{}, fmt.Errorf("%w: host command cannot self-assign a world driver, law, or administrative role", bridge.ErrForbidden)
		}
		if err := prayer.Sanctify(); err != nil {
			return bridge.AdmissionReceipt{}, errors.Join(bridge.ErrInvalidWire, err)
		}
		dependencies, err := normalizeDependencies(plan.RequiredEffects)
		if err != nil {
			return bridge.AdmissionReceipt{}, err
		}
		record.Receipt.Status = bridge.AdmissionAdmitted
		record.Prayer = &prayer
		record.Dependencies = dependencies
	}
	data, err := json.Marshal(record)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	err = entry.control.append(controlRecord{
		Kind:      "admit",
		Admission: &storedAdmission{ID: id, Moment: moment, Eligible: record.Prayer != nil, Data: data, Charge: charge},
	})
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	return record.Receipt, nil
}

func (proof runProof) currentAdmission(previous storedAdmission, receipt bridge.AdmissionReceipt) (bridge.AdmissionReceipt, error) {
	return proof.currentAdmissionInRead(previous, receipt, nil)
}

func (proof runProof) currentAdmissionInRead(previous storedAdmission, receipt bridge.AdmissionReceipt, batch *admissionBatchProof) (bridge.AdmissionReceipt, error) {
	control := proof.control
	if prior, refused := control.preflightRefusals[previous.ID]; refused {
		if err := proof.verifyNativeAnchor(&prior); err != nil {
			return bridge.AdmissionReceipt{}, err
		}
		receipt.Status = bridge.AdmissionRefused
		return receipt, nil
	}
	if cutID, settled := control.outcomes[previous.ID]; settled {
		verdict, err := proof.readAdmissionVerdict(cutID, previous.ID, batch)
		if err != nil {
			return bridge.AdmissionReceipt{}, err
		}
		receipt.Status = verdict.Status
		receipt.Evidence = verdict.Evidence
		if batch != nil && verdict.Evidence != nil {
			evidence := *verdict.Evidence
			receipt.Evidence = &evidence
		}
		return receipt, nil
	}
	if !previous.Eligible {
		return receipt, nil
	}

	if control.freeze == nil || previous.Moment != control.freeze.Moment {
		state := proof.native.State()
		// A native cutoff at this receipt's moment needs an authority join.
		// Work at other moments does not change this pending receipt.
		if (state.Open != nil && uint64(state.Open.Moment) == previous.Moment) ||
			(state.Latest != nil && uint64(state.Latest.Moment) == previous.Moment) {
			return bridge.AdmissionReceipt{}, heldUnknown(errors.New("native cutoff has no authority outcome for the admission"))
		}
		return receipt, nil
	}
	if control.frozen == nil {
		return bridge.AdmissionReceipt{}, heldUnknown(errors.New("admission cutoff is selected but not bound"))
	}
	_, nativeID, err := proof.checkFrozen(bridge.Digest(control.frozen.BridgeID))
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	if slices.Contains(control.frozen.Refused, previous.ID) {
		receipt.Status = bridge.AdmissionRefused
		return receipt, nil
	}
	state := proof.native.State()
	// A native ACK clears Started. The public verdict remains unknown
	// until the authority publishes its own settlement record.
	if state.Latest != nil && state.Latest.ID == nativeID {
		return bridge.AdmissionReceipt{}, heldUnknown(errors.New("native settlement has no published admission outcome"))
	}
	if runStateEvidence(proof.ref, *control, state).Status == "authority-held" {
		return bridge.AdmissionReceipt{}, heldUnknown(errors.New("admission cutoff and retained run evidence are not joined"))
	}
	if state.Started {
		receipt.Status = bridge.AdmissionHeldUnknown
	}
	return receipt, nil
}

func normalizeDependencies(values []EffectRequirement) ([]EffectRequirement, error) {
	dependencies := append([]EffectRequirement{}, values...)
	for _, value := range dependencies {
		if err := errors.Join(value.ID.Validate(), value.ReceiverID.Validate()); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(dependencies, func(left, right EffectRequirement) int {
		if left.ID < right.ID {
			return -1
		}
		if left.ID > right.ID {
			return 1
		}
		return 0
	})
	for i := 1; i < len(dependencies); i++ {
		if dependencies[i].ID == dependencies[i-1].ID && dependencies[i] != dependencies[i-1] {
			return nil, fmt.Errorf("%w: one effect refers to different durable receivers", bridge.ErrConflict)
		}
	}
	return slices.Compact(dependencies), nil
}

func decodeAdmission(stored storedAdmission, ref bridge.RunRef) (admissionRecord, error) {
	var value admissionRecord
	if err := json.Unmarshal(stored.Data, &value); err != nil {
		return value, errors.Join(errControlAmbiguous, err)
	}
	receipt := value.Receipt
	if receipt.ID != stored.ID || receipt.Run != ref || receipt.Target != bridge.NewCounter(stored.Moment) ||
		receipt.Evidence != nil || receipt.RequestDigest.Validate() != nil || stored.Eligible != (value.Prayer != nil) {
		return value, errControlAmbiguous
	}
	if value.Prayer != nil {
		prayer := value.Prayer
		dependencies, err := normalizeDependencies(value.Dependencies)
		if err != nil || !slices.Equal(value.Dependencies, dependencies) || receipt.Status != bridge.AdmissionAdmitted ||
			string(prayer.RunID) != ref.RunID || string(prayer.IntentID) != receipt.ID ||
			uint64(prayer.RequestedAt) != stored.Moment || prayer.Sanctify() != nil ||
			(prayer.Origin != spec.OriginResidentWill && prayer.Origin != spec.OriginBoundary) {
			return value, errControlAmbiguous
		}
	} else if receipt.Status != bridge.AdmissionRefused || len(value.Dependencies) != 0 {
		return value, errControlAmbiguous
	}
	return value, nil
}

// runStateEvidence projects the head and any published settlement from the
// same authority/native snapshot. It does not choose the next moment.
func runStateEvidence(ref bridge.RunRef, control controlState, state kernel.ManagedMomentState) bridge.RunState {
	result := bridge.RunState{Run: ref, Head: anchor(state.Head), Status: "active", WriterEpoch: bridge.NewCounter(control.epoch)}
	if result.Head == nil {
		result.Status = "authority-held"
		return result
	}
	if control.frozen != nil && (state.Open == nil || string(state.Open.ID) != control.frozen.NativeID) &&
		(state.Latest == nil || string(state.Latest.ID) != control.frozen.NativeID) {
		result.Status = "authority-held"
		return result
	}
	if control.lastCut != nil {
		if state.Latest == nil {
			result.Status = "authority-held"
			return result
		}
		if uint64(state.Latest.Moment) == control.lastMoment {
			if _, err := verifyCutProjection(ref, *control.lastCut, *state.Latest); err != nil {
				result.Status = "authority-held"
				return result
			}
			moment := bridge.NewCounter(control.lastMoment)
			result.LatestSealed = &moment
		} else if uint64(state.Latest.Moment) < control.lastMoment ||
			control.frozen == nil || string(state.Latest.ID) != control.frozen.NativeID {
			result.Status = "authority-held"
			return result
		}
		// A newer native ACK may appear before the bridge settlement does.
		// Its number is not published as LatestSealed until that join.
	} else if state.Latest != nil && (control.frozen == nil || string(state.Latest.ID) != control.frozen.NativeID) {
		result.Status = "authority-held"
		return result
	}
	return result
}

func runState(ref bridge.RunRef, clock spec.WorldClock, control controlState, state kernel.ManagedMomentState) bridge.RunState {
	result := runStateEvidence(ref, control, state)
	if result.Status == "authority-held" {
		return result
	}

	var next uint64
	last := uint64(clock.End)
	switch {
	case state.Started && string(state.Completeness) != bridge.Complete:
		result.Status = "stopped"
		return result
	case control.freeze != nil:
		if control.frozen == nil {
			result.Status = "freeze-pending"
			return result
		}
		result.Status = "frozen"
		if state.Sealed || control.freeze.Moment >= last {
			return result
		}
		next = control.freeze.Moment + 1
	case state.Open != nil:
		// Managed state must be supported by this run's authority control
		// stream. Unexplained native writes are a hold, not a new schedule.
		result.Status = "authority-held"
		return result
	case state.Sealed:
		result.Status = "sealed"
		if control.lastMoment >= last {
			result.Status = "clock-ended"
		}
		return result
	case control.lastCut != nil:
		next = control.lastMoment + 1
	default:
		next = uint64(clock.Start)
	}
	moment := bridge.NewCounter(next)
	result.NextUnfrozen = &moment
	return result
}
