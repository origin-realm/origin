package spec

import (
	"encoding/json"
	"errors"
	"fmt"
)

// CapabilityScope names a resolved privilege rather than a forgeable token claim.
type CapabilityScope string

const (
	ScopeDiscoverEvents  CapabilityScope = "ledger.discover"
	ScopeReadMetadata    CapabilityScope = "ledger.metadata.read"
	ScopeReadPayloadHash CapabilityScope = "ledger.payload-hash.read"
	ScopeReadPayload     CapabilityScope = "ledger.payload.read"
	ScopeReadMemoryClaim CapabilityScope = "memory.claim.read"
)

// Sanctify rejects a scope outside the closed vocabulary.
func (s CapabilityScope) Sanctify() error {
	switch s {
	case ScopeDiscoverEvents, ScopeReadMetadata, ScopeReadPayloadHash, ScopeReadPayload, ScopeReadMemoryClaim:
		return nil
	default:
		return fmt.Errorf("unknown capability scope %q", s)
	}
}

// ViewCapability is trusted, resolved authority applied inside CHRONOS.
type ViewCapability struct {
	CapabilityID CapabilityID      `json:"capability_id"`
	Holder       SelfID            `json:"holder"`
	Audience     string            `json:"audience"`
	AionID       RealmID           `json:"aion_id"`
	RunID        RunID             `json:"run_id"`
	Scopes       []CapabilityScope `json:"scopes"`
	Subjects     []SelfID          `json:"subjects"`
	EventTypes   []string          `json:"event_types"`
	From         LedgerPosition    `json:"from"`
	Through      LedgerPosition    `json:"through"`
	GrantedBy    EventID           `json:"granted_by"`
}

// Sanctify rejects ambient or unbounded authority.
func (c ViewCapability) Sanctify() error {
	if c.CapabilityID == "" || c.Holder == "" || c.Audience == "" || c.AionID == "" || c.RunID == "" || c.GrantedBy == "" {
		return errors.New("view capability lacks identity, audience, aion, run, or grant")
	}
	if _, known := AudienceRank(c.Audience); !known {
		return fmt.Errorf("unknown capability audience %q", c.Audience)
	}
	if len(c.Scopes) == 0 || c.From > c.Through {
		return errors.New("view capability lacks scope or has inverted range")
	}
	for _, scope := range c.Scopes {
		switch scope {
		case ScopeDiscoverEvents, ScopeReadMetadata, ScopeReadPayloadHash, ScopeReadPayload, ScopeReadMemoryClaim:
		default:
			return fmt.Errorf("unknown capability scope %q", scope)
		}
	}
	return nil
}

// RawLedger is kernel-internal authority and never a public projection.
type RawLedger struct {
	AionID RealmID  `json:"aion_id"`
	RunID  RunID    `json:"run_id"`
	Events []Decree `json:"events"`
}

// DisclosedEvent contains only fields a capability has lawfully opened.
type DisclosedEvent struct {
	EventID        EventID         `json:"event_id"`
	LedgerPosition LedgerPosition  `json:"ledger_position"`
	WorldTime      WorldMoment     `json:"world_time"`
	Subjects       []SubjectRef    `json:"subjects"`
	Type           string          `json:"type"`
	PayloadHash    *Hash           `json:"payload_hash,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
}

// Sanctify keeps a disclosed payload from walking around without its hash,
// and keeps a hash from naming any payload other than the one it seals —
// a stranger's hash on a disclosure is a forgery, not a convenience.
func (e DisclosedEvent) Sanctify() error {
	if e.EventID == "" || e.Type == "" {
		return errors.New("disclosed event lacks identity or type")
	}
	if e.Payload != nil && e.PayloadHash == nil {
		return errors.New("disclosed payload must carry its hash")
	}
	if e.Payload != nil && e.PayloadHash != nil {
		digest, err := CanonicalDigest(e.Payload)
		if err != nil {
			return fmt.Errorf("disclosed payload cannot be sealed: %w", err)
		}
		if digest != *e.PayloadHash {
			return errors.New("disclosed payload does not match its hash")
		}
	}
	return nil
}

// RedactedEvent discloses only existence and an immutable reason class.
type RedactedEvent struct {
	EventID        EventID        `json:"event_id"`
	LedgerPosition LedgerPosition `json:"ledger_position"`
	Reason         string         `json:"reason"`
}

// Sanctify keeps a redaction from hiding its own why.
func (e RedactedEvent) Sanctify() error {
	if e.EventID == "" || e.Reason == "" {
		return errors.New("redacted event lacks identity or reason")
	}
	return nil
}

// LedgerProjection is a disclosed-or-redacted sum, never a nullable raw event.
type LedgerProjection struct {
	Disclosed *DisclosedEvent `json:"disclosed,omitempty"`
	Redacted  *RedactedEvent  `json:"redacted,omitempty"`
}

// Sanctify requires one and only one projection branch, and that branch
// honest about its own invariant — a disclosed payload must carry its
// hash, a redaction must carry its why.
func (p LedgerProjection) Sanctify() error {
	if (p.Disclosed == nil) == (p.Redacted == nil) {
		return errors.New("projection must be exactly disclosed or redacted")
	}
	if p.Disclosed != nil {
		return p.Disclosed.Sanctify()
	}
	return p.Redacted.Sanctify()
}

// Scroll is the only ledger shape exposed beyond the kernel boundary.
type Scroll struct {
	CapabilityID CapabilityID       `json:"capability_id"`
	AionID       RealmID            `json:"aion_id"`
	RunID        RunID              `json:"run_id"`
	From         LedgerPosition     `json:"from"`
	Through      LedgerPosition     `json:"through"`
	StateHash    Hash               `json:"state_hash"`
	Events       []LedgerProjection `json:"events"`
}

// Sanctify keeps a scroll within its granted range and honest about state.
func (s Scroll) Sanctify() error {
	if s.CapabilityID == "" || s.AionID == "" || s.RunID == "" {
		return errors.New("scroll lacks capability, aion, or run")
	}
	if s.From > s.Through {
		return errors.New("scroll has inverted range")
	}
	if err := sanctifyHash("scroll state", s.StateHash); err != nil {
		return err
	}
	for _, projection := range s.Events {
		if err := projection.Sanctify(); err != nil {
			return err
		}
		var position LedgerPosition
		switch {
		case projection.Disclosed != nil:
			position = projection.Disclosed.LedgerPosition
		case projection.Redacted != nil:
			position = projection.Redacted.LedgerPosition
		}
		if position < s.From || position > s.Through {
			return errors.New("scroll holds an event outside its range")
		}
	}
	return nil
}

// Percept is authorized lived experience, not a direct copy of the Firmament.
type Percept struct {
	DeliveryEventID EventID         `json:"delivery_event_id"`
	SelfID          SelfID          `json:"self_id"`
	IncarnationID   IncarnationID   `json:"incarnation_id"`
	MindEpochID     MindEpochID     `json:"mind_epoch_id"`
	WorldTime       WorldMoment     `json:"world_time"`
	SourceEvents    []EventID       `json:"source_events"`
	CapabilityID    CapabilityID    `json:"capability_id"`
	ObservationHash Hash            `json:"observation_hash"`
	Observation     json.RawMessage `json:"observation"`
}

// Sanctify keeps a percept bound to one incarnation and one observation,
// and keeps the observation hash naming the exact bytes it holds — a
// stranger's hash on a percept is a forgery, not a convenience.
func (p Percept) Sanctify() error {
	if p.DeliveryEventID == "" || p.SelfID == "" || p.IncarnationID == "" || p.MindEpochID == "" || p.CapabilityID == "" {
		return errors.New("percept lacks delivery, identity, epoch, or capability")
	}
	if err := sanctifyHash("percept observation", p.ObservationHash); err != nil {
		return err
	}
	if err := sanctifyRaw("percept observation", p.Observation); err != nil {
		return err
	}
	if DigestOf(p.Observation) != p.ObservationHash {
		return errors.New("percept observation does not match its hash")
	}
	return nil
}

// MemoryCheckpointRef is the portable protocol face of an opaque NOUS state.
type MemoryCheckpointRef struct {
	Lineage      AncestryRef     `json:"lineage"`
	CheckpointID string          `json:"checkpoint_id"`
	CommittedBy  EventID         `json:"committed_by"`
	Visibility   VisibilityEdict `json:"visibility"`
}

// Sanctify keeps a checkpoint reference committed and visible.
func (r MemoryCheckpointRef) Sanctify() error {
	if r.CheckpointID == "" || r.CommittedBy == "" {
		return errors.New("memory checkpoint lacks identity or commitment")
	}
	if err := r.Lineage.Sanctify(); err != nil {
		return err
	}
	return r.Visibility.Sanctify()
}

// MemoryWriteReceipt proves that authorized experience entered an opaque store.
type MemoryWriteReceipt struct {
	ReceiptID      string      `json:"receipt_id"`
	PerceptEventID EventID     `json:"percept_event_id"`
	PriorHead      Hash        `json:"prior_head"`
	NewHead        Hash        `json:"new_head"`
	MindEpochID    MindEpochID `json:"mind_epoch_id"`
	CommittedBy    EventID     `json:"committed_by"`
}

// Sanctify keeps a write receipt chained to its percept and its heads,
// and keeps the receipt id the receipt's own seal — the digest of the
// receipt with the id empty, exactly as the observer renders it.
func (r MemoryWriteReceipt) Sanctify() error {
	if r.ReceiptID == "" || r.PerceptEventID == "" || r.MindEpochID == "" || r.CommittedBy == "" {
		return errors.New("memory receipt lacks identity, percept, epoch, or commitment")
	}
	if err := sanctifyHash("memory prior head", r.PriorHead); err != nil {
		return err
	}
	if err := sanctifyHash("memory new head", r.NewHead); err != nil {
		return err
	}
	sealed := r
	sealed.ReceiptID = ""
	digest, err := CanonicalDigest(sealed)
	if err != nil {
		return fmt.Errorf("memory receipt cannot be sealed: %w", err)
	}
	if string(digest) != r.ReceiptID {
		return errors.New("memory receipt does not seal itself")
	}
	return nil
}

// MemoryClaim is a bounded recall whose provenance does not make it world truth.
type MemoryClaim struct {
	ClaimID       string          `json:"claim_id"`
	SelfID        SelfID          `json:"self_id"`
	MindEpochID   MindEpochID     `json:"mind_epoch_id"`
	Claim         json.RawMessage `json:"claim"`
	SourceEvents  []EventID       `json:"source_events"`
	DerivedFrom   []string        `json:"derived_from"`
	ConfidencePPM uint32          `json:"confidence_ppm"`
	Visibility    VisibilityEdict `json:"visibility"`
}

// Sanctify keeps confidence integer-safe and every claim source-scoped.
func (c MemoryClaim) Sanctify() error {
	if c.ClaimID == "" || c.SelfID == "" || c.MindEpochID == "" || c.ConfidencePPM > 1_000_000 {
		return errors.New("memory claim lacks identity or has invalid confidence")
	}
	if err := sanctifyRaw("memory claim", c.Claim); err != nil {
		return err
	}
	if len(c.SourceEvents) == 0 && len(c.DerivedFrom) == 0 {
		return errors.New("memory claim lacks perception or derivation provenance")
	}
	return c.Visibility.Sanctify()
}
