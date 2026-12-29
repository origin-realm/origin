// Package protocol submits bounded resident intents to an authenticated run
// authority and reads their receipts without submitting them again. It does
// not grant standing, decide admission, or mutate world state itself.
package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

// MaxBodyBytes bounds the input JSON before normalization.
const MaxBodyBytes = 16 << 10

// MaxStatusBatchKeys is the maximum number of keys in a single SDK lookup.
const MaxStatusBatchKeys = 64

var ErrStatusBatchUnsupported = errors.New("resident protocol: batch receipt lookup is unavailable")

// IntentKind is one of the resident verbs this boundary accepts. The world
// still decides which of these verbs are installed and who may use them.
type IntentKind string

const (
	MessageSend    IntentKind = "message.send"
	RoleClaim      IntentKind = "role.claim"
	WorkSubmit     IntentKind = "work.submit"
	WorkTransition IntentKind = "work.transition"
)

// Intent is a proposal for an exact target moment. Body uses the existing
// Bridge admission argument shape: a JSON object of exact safe integers,
// booleans or strings. Auth is separate from the proposal.
type Intent struct {
	Run    bridge.RunRef
	Target bridge.Moment
	Key    string
	Kind   IntentKind
	Body   json.RawMessage
}

// AdmissionAPI is the authenticated authority boundary for resident intents.
// Admit owns durable idempotency. InspectAdmission is a non-creating lookup:
// it must authenticate the caller and enforce receipt ownership, not just
// permission to inspect the run. An unavailable receipt is an error, never a
// reason to submit or reserve the key.
type AdmissionAPI interface {
	Admit(context.Context, bridge.Auth, bridge.Admission) (bridge.AdmissionReceipt, error)
	InspectAdmission(context.Context, bridge.Auth, bridge.RunRef, string) (bridge.AdmissionReceipt, error)
}

// Service keeps no admission cache and does not retry authority operations.
type Service struct {
	admissions AdmissionAPI
}

// New binds the authenticated authority. It opens no run or writer.
func New(admissions AdmissionAPI) (*Service, error) {
	if admissions == nil {
		return nil, errors.New("resident protocol requires an admission authority")
	}
	return &Service{admissions: admissions}, nil
}

// Submit forwards one canonical proposal and returns the authority's receipt
// or refusal. In particular, it does not retry an unknown outcome.
func (s *Service) Submit(ctx context.Context, auth bridge.Auth, intent Intent) (bridge.AdmissionReceipt, error) {
	if err := checkContext(ctx); err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	switch intent.Kind {
	case MessageSend, RoleClaim, WorkSubmit, WorkTransition:
	default:
		return bridge.AdmissionReceipt{}, fmt.Errorf("%w: unsupported resident intent kind", bridge.ErrInvalidWire)
	}
	if len(intent.Body) > MaxBodyBytes {
		return bridge.AdmissionReceipt{}, fmt.Errorf("%w: resident intent body exceeds %d bytes", bridge.ErrInvalidWire, MaxBodyBytes)
	}
	request, err := bridge.NormalizeAdmission(bridge.Admission{
		Run: intent.Run, Target: intent.Target, Key: intent.Key, Verb: string(intent.Kind), Args: intent.Body,
	})
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	return s.admissions.Admit(ctx, auth, request)
}

// Status reads the current receipt for the authenticated caller's key. It
// always uses InspectAdmission, even on a missing, refused or unknown result.
func (s *Service) Status(ctx context.Context, auth bridge.Auth, run bridge.RunRef, key string) (bridge.AdmissionReceipt, error) {
	if err := checkContext(ctx); err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	for _, field := range []string{run.WorldID, run.RunID, key} {
		if field == "" || !utf8.ValidString(field) {
			return bridge.AdmissionReceipt{}, fmt.Errorf("%w: receipt lookup requires a run and key", bridge.ErrInvalidWire)
		}
	}
	return s.admissions.InspectAdmission(ctx, auth, run, key)
}

// StatusBatch requests one atomic, same-principal snapshot from an authority
// that supports batch lookup. Entries follow keys in input order; nil means
// that exact own key is absent. It never falls back to repeated Status calls.
func (s *Service) StatusBatch(ctx context.Context, auth bridge.Auth, run bridge.RunRef,
	keys []string,
) ([]*bridge.AdmissionReceipt, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if len(keys) == 0 || len(keys) > MaxStatusBatchKeys || run.WorldID == "" ||
		run.RunID == "" || !utf8.ValidString(run.WorldID) || !utf8.ValidString(run.RunID) {
		return nil, fmt.Errorf("%w: receipt batch requires a run and 1 to 64 keys", bridge.ErrInvalidWire)
	}
	for _, key := range keys {
		if key == "" || !utf8.ValidString(key) {
			return nil, fmt.Errorf("%w: receipt batch keys must be nonempty UTF-8", bridge.ErrInvalidWire)
		}
	}
	reader, ok := s.admissions.(interface {
		InspectAdmissions(context.Context, bridge.Auth, bridge.RunRef, []string) ([]*bridge.AdmissionReceipt, error)
	})
	if !ok {
		return nil, ErrStatusBatchUnsupported
	}
	receipts, err := reader.InspectAdmissions(ctx, auth, run, keys)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(receipts) != len(keys) {
		return nil, fmt.Errorf("%w: receipt batch length does not match its keys", bridge.ErrUnknownOutcome)
	}
	for _, receipt := range receipts {
		if receipt != nil && receipt.Run != run {
			return nil, fmt.Errorf("%w: receipt batch contains a different run", bridge.ErrUnknownOutcome)
		}
	}
	return receipts, nil
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: resident intent requires a context", bridge.ErrInvalidWire)
	}
	return ctx.Err()
}
