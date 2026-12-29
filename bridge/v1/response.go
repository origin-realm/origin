package bridge

import (
	"errors"
	"fmt"
	"slices"
)

const (
	VersionWriter           = "origin.run.writer/1"
	VersionRunState         = "origin.run.state-report/1"
	VersionAdmissionReceipt = "origin.run.admission-receipt/1"
	VersionFrozen           = "origin.run.frozen/1"
	VersionDriveReport      = "origin.run.drive-report/1"
	VersionCut              = "origin.run.cut/1"
	VersionRecoveryReport   = "origin.run.recovery-report/1"
)

type writerResponse struct {
	Writer Writer `json:"writer"`
}

// MarshalResponse serializes the result of a successful RunAuthority call.
// The writer response and cut handles travel only on authorized channels.
func MarshalResponse(response any) ([]byte, error) {
	var version string
	var run RunRef
	var flatten bool
	var err error
	switch value := response.(type) {
	case Writer:
		version = VersionWriter
		err = validateTokens(string(value))
		response = writerResponse{Writer: value}
	case RunState:
		version, run, flatten = VersionRunState, value.Run, true
		err = errors.Join(validateTokens(value.Status), nullableCounter(value.NextUnfrozen),
			nullableCounter(value.LatestSealed), validateCounter(value.WriterEpoch), nullableAnchor(value.Head))
	case AdmissionReceipt:
		version, run, flatten = VersionAdmissionReceipt, value.Run, true
		err = validateAdmissionReceipt(value)
	case Frozen:
		version, run, flatten = VersionFrozen, value.Run, true
		err = validateFrozen(value)
	case DriveReport:
		version = VersionDriveReport
		err = validateDriveReport(value)
		value.Outcomes = append([]Anchor{}, value.Outcomes...)
		value.Effects = append([]Effect{}, value.Effects...)
		response = value
	case Cut:
		version, run, flatten = VersionCut, value.Run, true
		err = validateCut(value)
		value.Effects = append([]Effect{}, value.Effects...)
		response = value
	case RecoveryReport:
		version = VersionRecoveryReport
		err = validateRecoveryReport(value)
		if value.LastSafe != nil {
			cut := *value.LastSafe
			cut.Effects = append([]Effect{}, cut.Effects...)
			value.LastSafe = &cut
		}
		value.Unresolved = append([]Effect{}, value.Unresolved...)
		response = value
	default:
		return nil, fmt.Errorf("%w: unsupported response type %T", ErrInvalidWire, response)
	}
	if err != nil {
		return nil, err
	}
	return marshalFlat(version, response, run, flatten)
}

// UnmarshalResponse validates response shapes. It does not prove the content
// came from the run's authority or that any referenced effect happened.
func UnmarshalResponse(raw []byte) (any, error) {
	wire, err := parseWire(raw)
	if err != nil {
		return nil, err
	}
	switch wire.version {
	case VersionWriter:
		result, err := decodeWire[writerResponse](wire, false, func(value any) ([]byte, error) {
			return MarshalResponse(value.(writerResponse).Writer)
		})
		if err != nil {
			return nil, err
		}
		return result.(writerResponse).Writer, nil
	case VersionRunState:
		return decodeWire[RunState](wire, true, MarshalResponse)
	case VersionAdmissionReceipt:
		return decodeWire[AdmissionReceipt](wire, true, MarshalResponse)
	case VersionFrozen:
		return decodeWire[Frozen](wire, true, MarshalResponse)
	case VersionDriveReport:
		return decodeWire[DriveReport](wire, false, MarshalResponse)
	case VersionCut:
		return decodeWire[Cut](wire, true, MarshalResponse)
	case VersionRecoveryReport:
		return decodeWire[RecoveryReport](wire, false, MarshalResponse)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownVersion, wire.version)
	}
}

func validateAdmissionReceipt(receipt AdmissionReceipt) error {
	switch receipt.Status {
	case AdmissionGranted, AdmissionDenied:
		if receipt.Evidence == nil {
			return fmt.Errorf("%w: a native verdict requires evidence", ErrInvalidWire)
		}
	case AdmissionAdmitted, AdmissionRefused, AdmissionHeldUnknown:
		if receipt.Evidence != nil {
			return fmt.Errorf("%w: a receipt without a native verdict cannot have evidence", ErrInvalidWire)
		}
	default:
		return fmt.Errorf("%w: invalid admission receipt status", ErrInvalidWire)
	}
	return errors.Join(validateTokens(receipt.ID), validateCounter(receipt.Target),
		receipt.RequestDigest.Validate(), nullableAnchor(receipt.Evidence))
}

func validateFrozen(value Frozen) error {
	if value.Epoch == "0" {
		return fmt.Errorf("%w: frozen frame requires a nonzero epoch", ErrInvalidWire)
	}
	return errors.Join(validateRun(value.Run), validateCounter(value.Moment), validateCounter(value.Epoch),
		validateDigests(value.ID, value.InputDigest, value.DriverPlanDigest, value.PreviousRoot))
}

func validateDriveReport(value DriveReport) error {
	if !slices.Contains([]string{DriveNotStarted, DriveCompletedAttempt, DrivePartial, DriveUnknown}, value.State) {
		return fmt.Errorf("%w: invalid drive state", ErrInvalidWire)
	}
	for _, anchor := range value.Outcomes {
		if err := anchor.Validate(); err != nil {
			return err
		}
	}
	return errors.Join(value.FrozenID.Validate(), nullableAnchor(value.Tail), validateEffects(value.Effects))
}

func validateCut(cut Cut) error {
	switch cut.Completeness {
	case Complete, Incomplete, Unknown:
	default:
		return fmt.Errorf("%w: invalid cut completeness", ErrInvalidWire)
	}
	if cut.Handle != nil {
		if !cut.Final || cut.Completeness != Complete || cut.Anchor == nil {
			return fmt.Errorf("%w: cut handle requires finality, completeness, and an anchor", ErrInvalidWire)
		}
		if err := validateTokens(string(*cut.Handle)); err != nil {
			return err
		}
	}
	if cut.Final && cut.Completeness == Complete && cut.Anchor == nil {
		return fmt.Errorf("%w: final complete cut requires an anchor", ErrInvalidWire)
	}
	return errors.Join(validateRun(cut.Run), validateCounter(cut.Moment), nullableAnchor(cut.Anchor),
		validateEffects(cut.Effects))
}

func validateRecoveryReport(value RecoveryReport) error {
	if value.LastSafe != nil && value.Open != nil && value.LastSafe.Run != value.Open.Run {
		return fmt.Errorf("%w: recovery report contains evidence from different runs", ErrInvalidWire)
	}
	if value.LastSafe != nil {
		if !value.LastSafe.Final || value.LastSafe.Completeness != Complete {
			return fmt.Errorf("%w: last safe cut must be final and complete", ErrInvalidWire)
		}
		if err := validateCut(*value.LastSafe); err != nil {
			return err
		}
	}
	if value.Open != nil {
		if err := validateFrozen(*value.Open); err != nil {
			return err
		}
	}
	return errors.Join(validateTokens(value.State), nullableAnchor(value.ObservedTail), validateEffects(value.Unresolved))
}

func validateEffects(effects []Effect) error {
	for _, effect := range effects {
		if err := effect.ID.Validate(); err != nil {
			return err
		}
		switch effect.Status {
		case EffectObserved:
			if effect.ReceiptDigest == nil {
				return fmt.Errorf("%w: observed effect requires a receipt digest", ErrInvalidWire)
			}
			if err := effect.ReceiptDigest.Validate(); err != nil {
				return err
			}
		case EffectPrepared, EffectNotStarted, EffectStarted, EffectUnknown:
			if effect.ReceiptDigest != nil {
				return fmt.Errorf("%w: unresolved effect cannot claim a receipt digest", ErrInvalidWire)
			}
		default:
			return fmt.Errorf("%w: invalid effect status", ErrInvalidWire)
		}
	}
	return nil
}

func nullableCounter(value *Counter) error {
	if value == nil {
		return nil
	}
	return validateCounter(*value)
}

func nullableAnchor(value *Anchor) error {
	if value == nil {
		return nil
	}
	return value.Validate()
}
