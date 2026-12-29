package resident

import (
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident/reading"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	// RecordVersion is the persisted attempt format implemented by this package.
	// Its phase/revision correspondence is fixed and validated on Restore.
	RecordVersion          uint32 = 1
	ContentRecordVersion   uint32 = 2
	inputHashDomain               = "origin-resident-attempt-input/1"
	contentInputHashDomain        = "origin-resident-attempt-input/2"
	maxChoices                    = 64
	maxChoiceIDBytes              = 64
	maxPetitionBytes              = 64 << 10
	maxReplyBytes                 = 256
	maxContentBytes               = 1024
	petitionMaxTokens             = 64
)

var (
	// ErrUnknown means a provider or submission boundary may have been crossed
	// and this adapter cannot safely repeat it.
	ErrUnknown = errors.New("resident: attempt outcome is unknown")
	// ErrConflict means a checkpoint refused changed immutable input or a stale
	// revision for the same logical attempt.
	ErrConflict = reading.ErrConflict
	// ErrStaleMoment means the frozen ExpectedMoment is no longer current.
	ErrStaleMoment = errors.New("resident: attempt expected moment is stale")
	// ErrInvalidRequest means host-owned attempt input is incomplete or unsafe.
	ErrInvalidRequest = reading.ErrInvalidRequest
	// ErrNoPercept means the current runtime exposes no matching authorized
	// delivery for the requested resident standing.
	ErrNoPercept = reading.ErrNoPercept
	// ErrInvalidAnswer means an oracle did not return exactly one offered ID.
	ErrInvalidAnswer = errors.New("resident: invalid provider answer")
	// ErrStopped means an already stopped attempt admits no more side effects.
	ErrStopped = errors.New("resident: attempt is stopped")
	// ErrNotProposed means submission was requested before a choice was saved.
	ErrNotProposed = errors.New("resident: attempt has no saved proposal")
)

// Choice is one complete host-authored action. The oracle sees only ID and
// Description; identity, authority, time, verb, targets, and payload remain
// host-owned.
type Choice struct {
	ID          string          `json:"id"`
	Description string          `json:"description"`
	VerbID      spec.VerbID     `json:"verb_id"`
	Targets     []string        `json:"targets"`
	Payload     json.RawMessage `json:"payload"`
}

// ContentInstruction is the host-authored shape of one content-producing
// attempt. The provider receives the instruction and a bounded envelope, never
// the verb, targets, law, destination, or a menu of choices.
type ContentInstruction struct {
	VerbID   spec.VerbID `json:"verb_id"`
	Targets  []string    `json:"targets,omitempty"`
	MaxBytes int         `json:"max_bytes"`
}

// Request identifies one logical decision. Runtime-derived run, scripture,
// moment, and Percept are deliberately absent. Exactly one of Choices or
// Content is non-empty; a content request has no offered choices.
type Request struct {
	RequestID     string              `json:"request_id"`
	PrayerID      spec.PrayerID       `json:"prayer_id"`
	SelfID        spec.SelfID         `json:"self_id"`
	IncarnationID spec.IncarnationID  `json:"incarnation_id"`
	MindEpochID   spec.MindEpochID    `json:"mind_epoch_id"`
	CausalParents []spec.EventID      `json:"causal_parents"`
	Instruction   string              `json:"instruction"`
	Choices       []Choice            `json:"choices"`
	Content       *ContentInstruction `json:"content,omitempty"`
}

// Phase is the latest host-acknowledged boundary of an Attempt.
type Phase string

const (
	PhasePrepared          Phase = "prepared"
	PhaseProviderStarted   Phase = "provider-started"
	PhaseProposed          Phase = "proposed"
	PhaseSubmissionStarted Phase = "submission-started"
	// PhaseSubmitted records only an observed pending queue acknowledgement.
	// It never means granted, denied, committed, or completed.
	PhaseSubmitted Phase = "submitted"
	PhaseStopped   Phase = "stopped"
)

// Record is one complete, revisioned host checkpoint. InputHash protects the
// immutable request, runtime identity, Percept, moment, and generated petition
// from accidental substitution. Answer and Proposal are mutable host-owned
// progress fields outside that seal. The host must supply its latest untampered
// full acknowledged Record; Restore validates correspondence, not authenticity
// or rollback. InputHash is not a protocol or history hash.
type Record struct {
	Version        uint32                   `json:"version"`
	Revision       uint64                   `json:"revision"`
	RunID          spec.RunID               `json:"run_id"`
	Scripture      spec.Hash                `json:"scripture"`
	Request        Request                  `json:"request"`
	ExpectedMoment spec.WorldMoment         `json:"expected_moment"`
	Percept        spec.Percept             `json:"percept"`
	InputHash      spec.Hash                `json:"input_hash"`
	Phase          Phase                    `json:"phase"`
	Answer         string                   `json:"answer,omitempty"`
	Proposal       *spec.SubmissionEnvelope `json:"proposal,omitempty"`
	Receipt        *kernel.SubmissionAnswer `json:"receipt,omitempty"`
	Reasons        []string                 `json:"reasons,omitempty"`
}

// Status is the operational result of one adapter call.
type Status string

const (
	// StatusPrepared reports that Submit found no saved proposal. The Attempt is
	// still prepared and can proceed through Propose.
	StatusPrepared  Status = "prepared"
	StatusProposed  Status = "proposed"
	StatusSubmitted Status = "submitted"
	StatusStopped   Status = "stopped"
	StatusUnknown   Status = "unknown"
)

// Result returns an owned record. Submitted means only that Submit returned a
// pending queue acknowledgement in this live Attempt instance.
type Result struct {
	Status Status `json:"status"`
	Record Record `json:"record"`
}

// Checkpoint must atomically create on expectedRevision zero or compare and
// replace the exact prior revision otherwise. Nil acknowledges that the full
// next Record is durably available under the host's stated failure model.
type Checkpoint func(expectedRevision uint64, next Record) error
