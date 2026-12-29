package bridge

import "errors"

// FailureCode is a machine-readable refusal that adapters can present without
// inspecting an authority's storage or transport diagnostics.
type FailureCode string

const (
	CodeInvalidWire            FailureCode = "invalid-wire"
	CodeUnknownVersion         FailureCode = "unknown-version"
	CodeConflict               FailureCode = "conflict"
	CodeIdempotencyKeyConflict FailureCode = "idempotency-key-conflict"
	CodeStaleExpectedRoot      FailureCode = "stale-expected-root"
	CodeWriterEpochConflict    FailureCode = "writer-epoch-conflict"
	CodeForbidden              FailureCode = "forbidden"
	CodeForbiddenSeatScope     FailureCode = "forbidden-seat-scope"
	CodeStaleWriter            FailureCode = "stale-writer"
	CodeHeldUnknown            FailureCode = "held-unknown"
	CodeAuthorityFailure       FailureCode = "authority-failure"
)

// Refusal preserves a specific domain code and optionally its diagnostic cause.
// The code is safe to return to the caller. The cause stays available to
// local diagnostics through Cause and does not join the public error chain.
type Refusal struct {
	Code  FailureCode
	Cause error `json:"-"`
}

func (refusal *Refusal) Error() string { return string(refusal.Code) }

func (refusal *Refusal) Is(target error) bool {
	class := failureClass(refusal.Code)
	return class != nil && target == class
}

func failureClass(code FailureCode) error {
	switch code {
	case CodeInvalidWire:
		return ErrInvalidWire
	case CodeUnknownVersion:
		return ErrUnknownVersion
	case CodeConflict, CodeIdempotencyKeyConflict, CodeStaleExpectedRoot, CodeWriterEpochConflict:
		return ErrConflict
	case CodeForbidden, CodeForbiddenSeatScope, CodeStaleWriter:
		return ErrForbidden
	case CodeHeldUnknown:
		return ErrUnknownOutcome
	default:
		return nil
	}
}

// CodeOf returns the refusal code carried by err, or the code of its broad
// class. A generic authority failure carries no assertion about effects.
func CodeOf(err error) FailureCode {
	if err == nil {
		return ""
	}
	var refusal *Refusal
	if errors.As(err, &refusal) && refusal != nil &&
		(refusal.Code == CodeAuthorityFailure || failureClass(refusal.Code) != nil) {
		return refusal.Code
	}
	switch {
	case errors.Is(err, ErrUnknownOutcome):
		return CodeHeldUnknown
	case errors.Is(err, ErrForbidden):
		return CodeForbidden
	case errors.Is(err, ErrConflict):
		return CodeConflict
	case errors.Is(err, ErrUnknownVersion):
		return CodeUnknownVersion
	case errors.Is(err, ErrInvalidWire):
		return CodeInvalidWire
	default:
		return CodeAuthorityFailure
	}
}
