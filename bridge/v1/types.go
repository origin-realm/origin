// Package bridge defines the version 1 contract between the ORIGIN run authority
// and its adapters. It does not implement authorization, persistence, or replay.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var (
	ErrInvalidWire    = errors.New("bridge/v1: invalid wire data")
	ErrUnknownVersion = errors.New("bridge/v1: unknown wire version")
	ErrConflict       = errors.New("bridge/v1: conflict")
	ErrForbidden      = errors.New("bridge/v1: forbidden")
	ErrUnknownOutcome = errors.New("bridge/v1: outcome unknown")
)

// Digest is a SHA-256 digest with a lowercase hexadecimal wire representation.
type Digest string

func (digest Digest) Validate() error {
	if len(digest) != 71 || !strings.HasPrefix(string(digest), "sha256:") {
		return fmt.Errorf("%w: expected a sha256 digest", ErrInvalidWire)
	}
	for _, digit := range digest[7:] {
		if !strings.ContainsRune("0123456789abcdef", digit) {
			return fmt.Errorf("%w: expected lowercase digest hex", ErrInvalidWire)
		}
	}
	return nil
}

// Counter is a uint64 serialized as a normalized decimal string.
type Counter string

func (counter Counter) Uint64() (uint64, error) {
	value, err := strconv.ParseUint(string(counter), 10, 64)
	if err != nil || strconv.FormatUint(value, 10) != string(counter) {
		return 0, fmt.Errorf("%w: expected a normalized uint64 string", ErrInvalidWire)
	}
	return value, nil
}

func NewCounter(value uint64) Counter { return Counter(strconv.FormatUint(value, 10)) }

type Moment = Counter

type RunRef struct {
	WorldID string `json:"world_id"`
	RunID   string `json:"run_id"`
}

// Anchor refers to an exact native journal record. The prefix includes the
// record's terminating newline, and positions start at one.
type Anchor struct {
	PrefixRoot    Digest  `json:"prefix_root"`
	Position      Counter `json:"position"`
	PayloadDigest Digest  `json:"payload_digest"`
}

func (anchor Anchor) Validate() error {
	position, err := anchor.Position.Uint64()
	if err != nil || position == 0 {
		return fmt.Errorf("%w: anchor position must be positive", ErrInvalidWire)
	}
	return errors.Join(anchor.PrefixRoot.Validate(), anchor.PayloadDigest.Validate())
}

// Match checks all three coordinates. Callers must independently bind the run
// and verify against its native journal.
func (anchor Anchor) Match(other Anchor) bool {
	return anchor == other && anchor.Validate() == nil
}

// Auth and Writer are opaque capability handles verified by the authority.
// Neither belongs to a request body. CutHandle identifies one immutable cut.
type Auth string
type Writer string
type CutHandle string

type OpenRunRequest struct {
	WorldID    string `json:"world_id"`
	Key        string `json:"idempotency_key"`
	Workspace  Digest `json:"workspace_digest"`
	Pack       Digest `json:"pack_digest"`
	CorpusRoot Digest `json:"corpus_root"`
	Policy     Digest `json:"policy_digest"`
	Generation Digest `json:"execution_generation"`
}

type AcquireWriterRequest struct {
	Run           RunRef  `json:"run"`
	ExpectedEpoch Counter `json:"expected_epoch"`
}

type StateRequest struct {
	Run RunRef `json:"run"`
}

type Admission struct {
	Run    RunRef          `json:"run"`
	Target Moment          `json:"target_moment"`
	Key    string          `json:"idempotency_key"`
	Verb   string          `json:"verb_id"`
	Args   json.RawMessage `json:"args"`
}

type AdmissionReceipt struct {
	ID            string  `json:"receipt_id"`
	Status        string  `json:"status"`
	Run           RunRef  `json:"run"`
	Target        Moment  `json:"target_moment"`
	RequestDigest Digest  `json:"request_digest"`
	Evidence      *Anchor `json:"evidence"`
}

type FreezeExpect struct {
	Moment       Moment `json:"moment"`
	PreviousRoot Digest `json:"previous_root"`
	Policy       Digest `json:"policy_digest"`
	Generation   Digest `json:"execution_generation"`
}

type FreezeRequest struct {
	Run RunRef `json:"run"`
	FreezeExpect
}

type Frozen struct {
	Run              RunRef  `json:"run"`
	Moment           Moment  `json:"moment"`
	ID               Digest  `json:"frozen_id"`
	InputDigest      Digest  `json:"frozen_inputs_digest"`
	DriverPlanDigest Digest  `json:"driver_plan_digest"`
	PreviousRoot     Digest  `json:"previous_root"`
	Epoch            Counter `json:"writer_epoch"`
}

type DriveRequest struct {
	Run      RunRef `json:"run"`
	FrozenID Digest `json:"frozen_id"`
}

type SettleRequest struct {
	Run      RunRef `json:"run"`
	FrozenID Digest `json:"frozen_id"`
}

type Effect struct {
	ID            Digest  `json:"effect_id"`
	Status        string  `json:"status"`
	ReceiptDigest *Digest `json:"receipt_digest"`
}

type DriveReport struct {
	FrozenID Digest   `json:"frozen_id"`
	State    string   `json:"state"`
	Tail     *Anchor  `json:"tail"`
	Outcomes []Anchor `json:"outcomes"`
	Effects  []Effect `json:"effects"`
}

type Cut struct {
	Run          RunRef     `json:"run"`
	Moment       Moment     `json:"moment"`
	Final        bool       `json:"final"`
	Completeness string     `json:"completeness"`
	Anchor       *Anchor    `json:"anchor"`
	Handle       *CutHandle `json:"handle"`
	Effects      []Effect   `json:"held_effects"`
}

type RunState struct {
	WriterEpoch     Counter `json:"writer_epoch"`
	Run             RunRef  `json:"run"`
	NextUnfrozen    *Moment `json:"next_unfrozen"`
	LatestSealed    *Moment `json:"latest_sealed"`
	Status          string  `json:"status"`
	OwnerIntervened bool    `json:"owner_intervened"`
	Head            *Anchor `json:"head"`
}

type RecoveryRequest struct {
	Run          RunRef `json:"run"`
	ExpectedRoot Digest `json:"expected_root"`
	Mode         string `json:"mode"`
}

type RecoveryReport struct {
	State        string   `json:"state"`
	LastSafe     *Cut     `json:"last_safe"`
	Open         *Frozen  `json:"open"`
	ObservedTail *Anchor  `json:"observed_tail"`
	Unresolved   []Effect `json:"unresolved"`
}

const (
	AdmissionAdmitted    = "admitted"
	AdmissionRefused     = "refused-unrecorded"
	AdmissionGranted     = "granted"
	AdmissionDenied      = "denied"
	AdmissionHeldUnknown = "held-unknown"

	DriveNotStarted       = "not-started"
	DriveCompletedAttempt = "completed-attempt"
	DrivePartial          = "partial"
	DriveUnknown          = "unknown"

	Complete   = "complete"
	Incomplete = "incomplete"
	Unknown    = "unknown"

	RecoverInspect       = "inspect"
	RecoverAdoptVerified = "adopt-verified"

	EffectPrepared   = "prepared"
	EffectNotStarted = "not-started"
	EffectStarted    = "started"
	EffectObserved   = "observed"
	EffectUnknown    = "unknown"
)

// RunAuthority owns live mutation and recovery for one run. A returned error
// may leave a durable prefix. Consult State or Recover to determine the outcome.
type RunAuthority interface {
	OpenRun(context.Context, Auth, OpenRunRequest) (RunState, error)
	AcquireWriter(context.Context, Auth, RunRef, Counter) (Writer, error)
	State(context.Context, Auth, RunRef) (RunState, error)
	Admit(context.Context, Auth, Admission) (AdmissionReceipt, error)
	Freeze(context.Context, Writer, RunRef, FreezeExpect) (Frozen, error)
	Drive(context.Context, Writer, RunRef, Digest) (DriveReport, error)
	Settle(context.Context, Writer, RunRef, Digest) (Cut, error)
	Recover(context.Context, Writer, RecoveryRequest) (RecoveryReport, error)
}
