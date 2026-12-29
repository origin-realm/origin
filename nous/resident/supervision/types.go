// Package supervision coordinates durable Host work around resident attempts.
// Its records are operational evidence. They are not CHRONOS deeds, Realm
// declarations, leases, or canonical world time.
package supervision

import (
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	StateVersion         uint32 = 1
	MaximumRoster               = 16
	MaximumMemoryRecords        = 512
	MaximumContextBytes         = 64 << 10
)

var (
	ErrConflict     = errors.New("resident supervision: durable evidence conflicts")
	ErrHeld         = errors.New("resident supervision: operation is held")
	ErrInvalid      = errors.New("resident supervision: invalid input")
	ErrNotFound     = errors.New("resident supervision: operation not found")
	ErrNotOwner     = errors.New("resident supervision: activation is not owner")
	ErrUnknown      = errors.New("resident supervision: effect outcome is unknown")
	ErrMemoryPolicy = errors.New("resident supervision: memory policy refuses context")
)

// Activation is held across every provider, submission, world and memory
// effect. A replacement may acquire it only after the old process is proven
// quiescent. Check must not silently renew or steal ownership.
type Activation interface {
	Check() error
	Close() error
}

// Store atomically appends one complete State revision. Commit must create
// revision one when expected is zero, or compare against exactly expected and
// append expected+1. Nil means the full next state is durably available under
// the implementation's declared failure model.
type Store interface {
	Load() (State, error)
	Commit(expected uint64, next State) error
}

type PhaseStatus string

const (
	PhasePlanning       PhaseStatus = "planning"
	PhasePrepared       PhaseStatus = "prepared"
	PhaseProposing      PhaseStatus = "proposing"
	PhaseProposalsReady PhaseStatus = "proposals-ready"
	PhaseQueueing       PhaseStatus = "queueing"
	PhaseProcessing     PhaseStatus = "processing"
	PhaseMemory         PhaseStatus = "memory"
	PhaseComplete       PhaseStatus = "complete"
	PhaseHeld           PhaseStatus = "held"
)

type HoldKind string

const (
	HoldProviderUnknown HoldKind = "provider-unknown"
	HoldAdvisoryUnknown HoldKind = "advisory-unknown"
	HoldEffectUnknown   HoldKind = "effect-unknown"
	HoldPartial         HoldKind = "partial"
	HoldConflict        HoldKind = "conflict"
	HoldMemory          HoldKind = "memory"
	HoldOwnership       HoldKind = "ownership"
	HoldStale           HoldKind = "stale"
)

// Task is fixed Host-authored material. Memory enters cognition only through
// the separately validated Selection assembled with it.
type Task struct {
	Name     string          `json:"name"`
	Material json.RawMessage `json:"material"`
}

// Work is one offered resident operation. Request and prayer identities must
// remain stable across process recovery.
type Work struct {
	RequestID     string             `json:"request_id"`
	PrayerID      spec.PrayerID      `json:"prayer_id"`
	SelfID        spec.SelfID        `json:"self_id"`
	IncarnationID spec.IncarnationID `json:"incarnation_id"`
	MindEpochID   spec.MindEpochID   `json:"mind_epoch_id"`
	CausalParents []spec.EventID     `json:"causal_parents"`
	Task          Task               `json:"task"`
	Choices       []resident.Choice  `json:"choices"`
	Limits        SelectionLimits    `json:"limits"`
}

// MemoryProjection names the provider-visible memory format. The zero value
// is the historical format for existing config, grants and sealed phases.
type MemoryProjection string

// MemoryProjectionV1 preserves authorized provenance without disclosing
// installation-wide record positions in the provider's memory array.
const MemoryProjectionV1 MemoryProjection = "resident-memory/v1"

// MemoryProjectionV2 is opt-in for declared choice seats. The last
// acknowledged choice and verdict may accompany their own delivered
// observation. No other answer, reason text or grant is projected.
const MemoryProjectionV2 MemoryProjection = "resident-memory/v2"

// SelectionLimits binds the display format and its limits to trusted
// configuration or a work grant. Bytes measures the canonical memory array,
// including its brackets and separators.
type SelectionLimits struct {
	Records    int              `json:"records"`
	Bytes      int              `json:"bytes"`
	Projection MemoryProjection `json:"memory_projection,omitempty"`
}

type PhasePlan struct {
	PhaseID          string             `json:"phase_id"`
	RunID            spec.RunID         `json:"run_id"`
	Scripture        spec.Hash          `json:"scripture"`
	ExpectedMoment   spec.WorldMoment   `json:"expected_moment"`
	PreHistoryCount  int                `json:"pre_history_count"`
	PreHistoryDigest spec.Hash          `json:"pre_history_digest"`
	Roster           []string           `json:"roster"`
	Requests         []resident.Request `json:"requests"`
	PlanDigest       spec.Hash          `json:"plan_digest"`
	GrantID          string             `json:"grant_id,omitempty"`
	GrantDigest      spec.Hash          `json:"grant_digest,omitempty"`
	GrantPhase       int                `json:"grant_phase,omitempty"`
}

type PhaseCompletion struct {
	PlanDigest       spec.Hash      `json:"plan_digest"`
	HistoryCount     int            `json:"history_count"`
	HistoryDigest    spec.Hash      `json:"history_digest"`
	ResultDigest     spec.Hash      `json:"result_digest"`
	LastEventID      spec.EventID   `json:"last_event_id"`
	Outcomes         []Outcome      `json:"outcomes"`
	DeliveryEventIDs []spec.EventID `json:"delivery_event_ids"`
}

type Hold struct {
	Kind              HoldKind     `json:"kind"`
	Reason            string       `json:"reason"`
	KnownHistoryCount int          `json:"known_history_count"`
	KnownLastEventID  spec.EventID `json:"known_last_event_id,omitempty"`
}

type PhaseRecord struct {
	Plan       PhasePlan         `json:"plan"`
	Status     PhaseStatus       `json:"status"`
	Attempts   []resident.Record `json:"attempts"`
	Drained    []spec.Prayer     `json:"drained,omitempty"`
	Completion *PhaseCompletion  `json:"completion,omitempty"`
	MemoryAcks []MemoryAck       `json:"memory_acks,omitempty"`
	Hold       *Hold             `json:"hold,omitempty"`
}

type Outcome struct {
	PrayerID spec.PrayerID `json:"prayer_id"`
	Type     string        `json:"type"`
	Reason   string        `json:"reason,omitempty"`
	CauseID  spec.EventID  `json:"cause_event_id"`
	EventID  spec.EventID  `json:"outcome_event_id"`
}

// MemoryRecord is one immutable Host-memory version. Delivery receipt and
// Store acknowledgement are deliberately separate fields and types.
type MemoryRecord struct {
	Kind          string                      `json:"kind,omitempty"`
	RecordID      string                      `json:"record_id"`
	Version       uint64                      `json:"version"`
	SelfID        spec.SelfID                 `json:"self_id"`
	IncarnationID spec.IncarnationID          `json:"incarnation_id"`
	MindEpochID   spec.MindEpochID            `json:"mind_epoch_id"`
	RunID         spec.RunID                  `json:"run_id"`
	Scripture     spec.Hash                   `json:"scripture"`
	Delivery      genesis.ObservationDelivery `json:"delivery"`
	Outcome       *Outcome                    `json:"outcome,omitempty"`
	Content       json.RawMessage             `json:"content"`
	Evidence      []spec.EventID              `json:"evidence"`
	Supersedes    string                      `json:"supersedes,omitempty"`
	DerivedFrom   []string                    `json:"derived_from,omitempty"`
	RecordDigest  spec.Hash                   `json:"record_digest"`
}

type MemoryAck struct {
	RecordID       string    `json:"record_id"`
	ReceiptID      string    `json:"receipt_id"`
	PriorStoreRoot spec.Hash `json:"prior_store_root"`
	NewStoreRoot   spec.Hash `json:"new_store_root"`
	StoreRevision  uint64    `json:"store_revision"`
}

type MemoryState struct {
	Root    spec.Hash      `json:"root"`
	Records []MemoryRecord `json:"records"`
	Acks    []MemoryAck    `json:"acks"`
}

type State struct {
	Version       uint32          `json:"version"`
	Revision      uint64          `json:"revision"`
	RunID         spec.RunID      `json:"run_id"`
	Scripture     spec.Hash       `json:"scripture"`
	Phases        []PhaseRecord   `json:"phases"`
	Memory        MemoryState     `json:"memory"`
	Config        Config          `json:"config"`
	ConfigDigest  spec.Hash       `json:"config_digest"`
	Boundaries    []Boundary      `json:"boundaries"`
	Correction    *MemoryRecord   `json:"correction,omitempty"`
	Services      *ServiceBinding `json:"services,omitempty"`
	WorkAuthority *WorkAuthority  `json:"work_authority,omitempty"`
}

type Eligibility struct {
	RunID                spec.RunID         `json:"run_id"`
	Scripture            spec.Hash          `json:"scripture"`
	Policy               spec.MemoryEdict   `json:"policy"`
	SelfID               spec.SelfID        `json:"self_id"`
	IncarnationID        spec.IncarnationID `json:"incarnation_id"`
	MindEpochID          spec.MindEpochID   `json:"mind_epoch_id"`
	ImportedMemorySealed bool               `json:"imported_memory_sealed"`
	Limits               SelectionLimits    `json:"limits"`
}

type Selection struct {
	Eligibility Eligibility `json:"eligibility"`
	// Records are private proof material. Only Canonical can enter cognition.
	Records   []MemoryRecord  `json:"records"`
	Canonical json.RawMessage `json:"canonical"`
	Digest    spec.Hash       `json:"digest"`
	proof     *selectionProof
}

type Diagnosis struct {
	PhaseID        string            `json:"phase_id"`
	Status         PhaseStatus       `json:"status"`
	Hold           *Hold             `json:"hold,omitempty"`
	ExpectedMoment spec.WorldMoment  `json:"expected_moment"`
	CurrentMoment  *spec.WorldMoment `json:"current_moment,omitempty"`
	HistoryCount   int               `json:"history_count"`
	Completed      bool              `json:"completed"`
	MemoryPending  []string          `json:"memory_pending"`
	// RecoveryAdvice describes an acknowledged effect still in PhaseMemory.
	// Completed alone concerns the world effect; nil MemoryPending is not zero.
	RecoveryAdvice string `json:"-"`
}
