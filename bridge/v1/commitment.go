package bridge

import (
	"errors"
	"fmt"
	"slices"
	"unicode/utf16"
)

type InputCommitment struct {
	IntentID      string `json:"intent_id"`
	RequestDigest Digest `json:"request_digest"`
}

type DriverCommitment struct {
	DriverID         string `json:"driver_id"`
	SubmissionDigest Digest `json:"submission_digest"`
}

// InputSetDigest commits to admitted inputs sorted by intent ID. Duplicate
// identities are ambiguous even when the request digests are identical.
func InputSetDigest(inputs []InputCommitment) (Digest, error) {
	ordered := append([]InputCommitment{}, inputs...)
	slices.SortFunc(ordered, func(left, right InputCommitment) int {
		return compareUTF16(left.IntentID, right.IntentID)
	})
	for index, input := range ordered {
		if err := errors.Join(validateTokens(input.IntentID), input.RequestDigest.Validate()); err != nil {
			return "", err
		}
		if index > 0 && input.IntentID == ordered[index-1].IntentID {
			return "", &WireError{Code: "duplicate_intent_id"}
		}
	}
	return digestValue(DomainRunInputs, ordered)
}

// DriverPlanDigest commits to the plan's execution order. Sorting here would
// make distinct driver schedules share a commitment.
func DriverPlanDigest(drivers []DriverCommitment) (Digest, error) {
	seen := make(map[string]struct{}, len(drivers))
	for _, driver := range drivers {
		if err := errors.Join(validateTokens(driver.DriverID), driver.SubmissionDigest.Validate()); err != nil {
			return "", err
		}
		if _, duplicate := seen[driver.DriverID]; duplicate {
			return "", &WireError{Code: "duplicate_driver_id"}
		}
		seen[driver.DriverID] = struct{}{}
	}
	return digestValue(DomainRunDrivers, append([]DriverCommitment{}, drivers...))
}

type frozenOpenFrame struct {
	Version string `json:"v"`
	RunRef
	Moment           Moment  `json:"moment"`
	Epoch            Counter `json:"writer_epoch"`
	PreviousRoot     Digest  `json:"previous_root"`
	InputDigest      Digest  `json:"frozen_inputs_digest"`
	DriverPlanDigest Digest  `json:"driver_plan_digest"`
	Policy           Digest  `json:"policy_digest"`
	Generation       Digest  `json:"execution_generation"`
}

// FrozenOpenDigest binds the authoritative open frame, with its own ID absent.
// The input and driver digests must come from the actual durable frozen plan.
func FrozenOpenDigest(frozen Frozen, expect FreezeExpect) (Digest, error) {
	if err := errors.Join(validateRun(frozen.Run), validateFreeze(expect), validateCounter(frozen.Epoch),
		validateDigests(frozen.InputDigest, frozen.DriverPlanDigest)); err != nil {
		return "", err
	}
	if frozen.Moment != expect.Moment || frozen.PreviousRoot != expect.PreviousRoot || frozen.Epoch == "0" {
		return "", fmt.Errorf("%w: mismatched or unfenced open frame", ErrInvalidWire)
	}
	return digestValue(DomainRunOpen, frozenOpenFrame{
		Version: "origin.run.open/1", RunRef: frozen.Run, Moment: frozen.Moment, Epoch: frozen.Epoch,
		PreviousRoot: frozen.PreviousRoot, InputDigest: frozen.InputDigest, DriverPlanDigest: frozen.DriverPlanDigest,
		Policy: expect.Policy, Generation: expect.Generation,
	})
}

// AdmissionDigest commits to the authority-derived principal as well as to the
// submitted request. Only authenticated code supplies principal.
func AdmissionDigest(principal string, admission Admission) (Digest, error) {
	normalized, err := NormalizeAdmission(admission)
	if err := errors.Join(validateTokens(principal), err); err != nil {
		return "", err
	}
	// The private decision-vector layout is stable and distinct from the
	// caller's body. That body cannot set its own principal.
	value := map[string]any{
		"v": VersionAdmit, "world_id": normalized.Run.WorldID, "run": normalized.Run.RunID,
		"principal": principal, "key": normalized.Key, "verb_id": normalized.Verb,
		"target_moment": normalized.Target, "args": normalized.Args,
	}
	return digestValue("", value)
}

func digestValue(domain string, value any) (Digest, error) {
	canonical, err := marshalCanonical(value)
	if err != nil {
		return "", err
	}
	return DomainDigest(domain, canonical), nil
}

func compareUTF16(left, right string) int {
	return slices.Compare(utf16.Encode([]rune(left)), utf16.Encode([]rune(right)))
}
