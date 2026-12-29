package spec

import (
	"errors"
	"fmt"
)

// LifeState is the declared condition of one incarnation.
type LifeState string

const (
	LifeUnborn        LifeState = "unborn"
	LifeActive        LifeState = "active"
	LifeIncapacitated LifeState = "incapacitated"
	LifeDead          LifeState = "dead"
	LifeDissolved     LifeState = "dissolved"
	LifeDeparted      LifeState = "departed"
)

// Sanctify rejects hidden life states.
func (s LifeState) Sanctify() error {
	switch s {
	case LifeUnborn, LifeActive, LifeIncapacitated, LifeDead, LifeDissolved, LifeDeparted:
		return nil
	default:
		return fmt.Errorf("unknown life state %q", s)
	}
}

// MayBecome names the protocol-level forward edges an aion may govern.
func (s LifeState) MayBecome(next LifeState) bool {
	switch s {
	case LifeUnborn:
		return next == LifeActive || next == LifeDissolved
	case LifeActive:
		return next == LifeIncapacitated || next == LifeDead || next == LifeDissolved || next == LifeDeparted
	case LifeIncapacitated:
		return next == LifeActive || next == LifeDead || next == LifeDissolved || next == LifeDeparted
	case LifeDead:
		return next == LifeActive
	default:
		return false
	}
}

// Disposition is the aion-instance consequence of a terminal predicate.
type Disposition string

const (
	DispositionExit    Disposition = "exit"
	DispositionDeath   Disposition = "death"
	DispositionSuspend Disposition = "suspend"
	DispositionLoop    Disposition = "loop"
	DispositionSeal    Disposition = "seal"
	DispositionFork    Disposition = "fork"
)

// Sanctify rejects an ending without a known consequence.
func (d Disposition) Sanctify() error {
	switch d {
	case DispositionExit, DispositionDeath, DispositionSuspend, DispositionLoop, DispositionSeal, DispositionFork:
		return nil
	default:
		return fmt.Errorf("unknown disposition %q", d)
	}
}

// AncestryRef exposes integrity and ancestry without exposing cognition.
type AncestryRef struct {
	RootHash      Hash        `json:"root_hash"`
	HeadHash      Hash        `json:"head_hash"`
	MindEpochID   MindEpochID `json:"mind_epoch_id"`
	SchemaVersion string      `json:"schema_version"`
}

// Sanctify binds a portable lineage to one versioned epoch.
func (r AncestryRef) Sanctify() error {
	if err := sanctifyHash("memory root_hash", r.RootHash); err != nil {
		return err
	}
	if err := sanctifyHash("memory head_hash", r.HeadHash); err != nil {
		return err
	}
	if err := sanctifyName("mind_epoch_id", string(r.MindEpochID)); err != nil {
		return err
	}
	return sanctifyVersion("memory schema version", r.SchemaVersion)
}

// LedgerLineageRef names history without granting authority to read it.
type LedgerLineageRef struct {
	RunID       RunID          `json:"run_id"`
	HeadEventID EventID        `json:"head_event_id"`
	Position    LedgerPosition `json:"position"`
	HeadHash    Hash           `json:"head_hash"`
}

// Sanctify keeps a lineage reference from pointing at nothing.
func (r LedgerLineageRef) Sanctify() error {
	if r.RunID == "" || r.HeadEventID == "" {
		return errors.New("ledger lineage lacks run or head event")
	}
	return sanctifyHash("ledger lineage head", r.HeadHash)
}

// Subject records operational continuity without asserting a soul substance.
type Subject struct {
	SelfID         SelfID         `json:"self_id"`
	ContinuityRoot ContinuityRoot `json:"continuity_root"`
	MindEpochID    MindEpochID    `json:"mind_epoch_id"`
	MemoryLineage  AncestryRef    `json:"memory_lineage"`
	CreatedBy      EventID        `json:"created_by"`
}

// Sanctify rejects a subject without a root or a founding event.
func (s Subject) Sanctify() error {
	if s.SelfID == "" || s.ContinuityRoot == "" || s.MindEpochID == "" || s.CreatedBy == "" {
		return errors.New("subject lacks identity, root, epoch, or founding event")
	}
	return s.MemoryLineage.Sanctify()
}

// Incarnation is one aion-local embodied life.
type Incarnation struct {
	IncarnationID IncarnationID `json:"incarnation_id"`
	SelfID        SelfID        `json:"self_id"`
	AionID        RealmID       `json:"aion_id"`
	BodyID        BodyID        `json:"body_id"`
	LifeState     LifeState     `json:"life_state"`
	Location      LocationID    `json:"location"`
	MindEpochID   MindEpochID   `json:"mind_epoch_id"`
	CreatedBy     EventID       `json:"created_by"`
}

// Sanctify rejects a bodiless or unplaced incarnation.
func (i Incarnation) Sanctify() error {
	if i.IncarnationID == "" || i.SelfID == "" || i.AionID == "" || i.BodyID == "" ||
		i.Location == "" || i.MindEpochID == "" || i.CreatedBy == "" {
		return errors.New("incarnation lacks identity, aion, body, place, epoch, or founding event")
	}
	return i.LifeState.Sanctify()
}

// LeaseState separates an embodied life from the right to act through it.
type LeaseState string

const (
	LeaseActive   LeaseState = "active"
	LeaseReleased LeaseState = "released"
	LeaseExpired  LeaseState = "expired"
)

// Sanctify rejects a hidden lease state.
func (s LeaseState) Sanctify() error {
	switch s {
	case LeaseActive, LeaseReleased, LeaseExpired:
		return nil
	default:
		return fmt.Errorf("unknown lease state %q", s)
	}
}

// IncarnationLease makes one active body per continuity root enforceable.
type IncarnationLease struct {
	LeaseID        LeaseID         `json:"lease_id"`
	ContinuityRoot ContinuityRoot  `json:"continuity_root"`
	IncarnationID  IncarnationID   `json:"incarnation_id"`
	State          LeaseState      `json:"state"`
	AcquiredAt     LedgerPosition  `json:"acquired_at"`
	ReleasedAt     *LedgerPosition `json:"released_at,omitempty"`
	AcquiredBy     EventID         `json:"acquired_by"`
	ReleasedBy     *EventID        `json:"released_by,omitempty"`
}

// Sanctify rejects a lease whose release cannot be audited.
func (l IncarnationLease) Sanctify() error {
	if l.LeaseID == "" || l.ContinuityRoot == "" || l.IncarnationID == "" || l.AcquiredBy == "" {
		return errors.New("lease lacks identity, root, incarnation, or acquiring event")
	}
	switch l.State {
	case LeaseActive:
		if l.ReleasedAt != nil || l.ReleasedBy != nil {
			return errors.New("active lease bears release fields")
		}
	case LeaseReleased, LeaseExpired:
		if l.ReleasedAt == nil || l.ReleasedBy == nil || *l.ReleasedAt < l.AcquiredAt {
			return errors.New("closed lease lacks a valid release")
		}
	default:
		return fmt.Errorf("unknown lease state %q", l.State)
	}
	return nil
}

// SubjectFork records duplication as lineage rather than silent replication.
type SubjectFork struct {
	ForkEventID     EventID          `json:"fork_event_id"`
	ParentSelfID    SelfID           `json:"parent_self_id"`
	ParentRoot      ContinuityRoot   `json:"parent_root"`
	ReleasedLeaseID LeaseID          `json:"released_lease_id"`
	ChildSelfIDs    []SelfID         `json:"child_self_ids"`
	ChildRoots      []ContinuityRoot `json:"child_roots"`
	At              LedgerPosition   `json:"at"`
}

// Sanctify requires every forked branch to receive a new audit referent.
func (f SubjectFork) Sanctify() error {
	if f.ForkEventID == "" || f.ParentSelfID == "" || f.ParentRoot == "" || f.ReleasedLeaseID == "" {
		return errors.New("fork lacks parent or release provenance")
	}
	if len(f.ChildSelfIDs) < 2 || len(f.ChildSelfIDs) != len(f.ChildRoots) {
		return errors.New("fork requires at least two paired child identities and roots")
	}
	if err := sanctifyUnique("child self_id", f.ChildSelfIDs); err != nil {
		return err
	}
	if err := sanctifyUnique("child continuity_root", f.ChildRoots); err != nil {
		return err
	}
	for index := range f.ChildSelfIDs {
		if f.ChildSelfIDs[index] == f.ParentSelfID || f.ChildRoots[index] == f.ParentRoot {
			return errors.New("fork child must not reuse parent identity or root")
		}
	}
	return nil
}
