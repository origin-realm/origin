package genesis

import (
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/origin-realm/origin/proto/spec"
)

// The subject store holds Subjects, Incarnations, and Leases as
// authoritative records. It is not a mutation path of its own: the kernel
// calls these methods only after the stone has carved the event that proves
// them, exactly as State accepts only receipt-verified writes. The lease
// invariant — one active lease per continuity root — lives here and nowhere
// else; a second store enforcing it would be the second implementation the
// plan forbids.
type SubjectStore struct {
	seal              sync.Mutex
	subjects          map[spec.SelfID]spec.Subject
	incarnations      map[spec.IncarnationID]spec.Incarnation
	leases            map[spec.LeaseID]spec.IncarnationLease
	activeLeaseByRoot map[spec.ContinuityRoot]spec.LeaseID
}

var (
	ErrLeaseHeld          = errors.New("genesis: the continuity root already holds an active lease")
	ErrNoLease            = errors.New("genesis: the continuity root holds no active lease")
	ErrLeaseUnknown       = errors.New("genesis: no such lease")
	ErrLeaseIdentity      = errors.New("genesis: a lease identity conflicts with the recorded one")
	ErrLifeEdge           = errors.New("genesis: the life edge is not a forward edge of the covenant's graph")
	ErrSubjectFounder     = errors.New("genesis: a subject's founding event cannot change")
	ErrIncarnationFounder = errors.New("genesis: an incarnation's identity or founding event cannot change")
)

func NewSubjectStore() *SubjectStore {
	return &SubjectStore{
		subjects:          make(map[spec.SelfID]spec.Subject),
		incarnations:      make(map[spec.IncarnationID]spec.Incarnation),
		leases:            make(map[spec.LeaseID]spec.IncarnationLease),
		activeLeaseByRoot: make(map[spec.ContinuityRoot]spec.LeaseID),
	}
}

// ApplySubject records a founding subject or an epoch change. A subject that
// already exists may change only its mind epoch and memory lineage; its
// identity, continuity root, and founding event are immutable.
func (s *SubjectStore) ApplySubject(eventID spec.EventID, subject spec.Subject) error {
	if err := subject.Sanctify(); err != nil {
		return fmt.Errorf("genesis: refused subject: %w", err)
	}
	s.seal.Lock()
	defer s.seal.Unlock()
	existing, present := s.subjects[subject.SelfID]
	if !present {
		s.subjects[subject.SelfID] = ownedSubject(subject)
		return nil
	}
	if subject.ContinuityRoot != existing.ContinuityRoot || subject.CreatedBy != existing.CreatedBy {
		return ErrSubjectFounder
	}
	if subject.MindEpochID == existing.MindEpochID && subject.MemoryLineage == existing.MemoryLineage {
		return nil
	}
	existing.MindEpochID = subject.MindEpochID
	existing.MemoryLineage = subject.MemoryLineage
	s.subjects[subject.SelfID] = existing
	return nil
}

// ApplyIncarnation records a founding incarnation or one forward life edge
// of the covenant's graph. Identity fields are immutable; the life state may
// move only along the graph, and a repeated application of the state the
// store already holds is idempotent.
func (s *SubjectStore) ApplyIncarnation(eventID spec.EventID, incarnation spec.Incarnation) error {
	if err := incarnation.Sanctify(); err != nil {
		return fmt.Errorf("genesis: refused incarnation: %w", err)
	}
	s.seal.Lock()
	defer s.seal.Unlock()
	existing, present := s.incarnations[incarnation.IncarnationID]
	if !present {
		s.incarnations[incarnation.IncarnationID] = ownedIncarnation(incarnation)
		return nil
	}
	if incarnation.SelfID != existing.SelfID || incarnation.AionID != existing.AionID ||
		incarnation.BodyID != existing.BodyID || incarnation.CreatedBy != existing.CreatedBy ||
		incarnation.MindEpochID != existing.MindEpochID {
		return ErrIncarnationFounder
	}
	if incarnation.LifeState == existing.LifeState {
		existing.Location = incarnation.Location
		s.incarnations[incarnation.IncarnationID] = existing
		return nil
	}
	if !existing.LifeState.MayBecome(incarnation.LifeState) {
		return ErrLifeEdge
	}
	existing.LifeState = incarnation.LifeState
	existing.Location = incarnation.Location
	s.incarnations[incarnation.IncarnationID] = existing
	return nil
}

// AcquireLease enforces one active lease per continuity root. An idempotent
// retry that presents the same lease for the same root recovers the recorded
// lease; any other lease on a held root is refused.
func (s *SubjectStore) AcquireLease(lease spec.IncarnationLease) error {
	if err := lease.Sanctify(); err != nil {
		return fmt.Errorf("genesis: refused lease: %w", err)
	}
	s.seal.Lock()
	defer s.seal.Unlock()
	if heldID, held := s.activeLeaseByRoot[lease.ContinuityRoot]; held {
		if heldID == lease.LeaseID {
			recorded := s.leases[heldID]
			if recorded.IncarnationID == lease.IncarnationID {
				return nil
			}
			return ErrLeaseIdentity
		}
		return ErrLeaseHeld
	}
	s.leases[lease.LeaseID] = lease
	s.activeLeaseByRoot[lease.ContinuityRoot] = lease.LeaseID
	return nil
}

// ReleaseLease closes a lease and frees its root. Releasing the same lease
// with the same event is idempotent; a conflicting release is refused.
func (s *SubjectStore) ReleaseLease(leaseID spec.LeaseID, eventID spec.EventID, position spec.LedgerPosition) error {
	s.seal.Lock()
	defer s.seal.Unlock()
	lease, present := s.leases[leaseID]
	if !present {
		return ErrLeaseUnknown
	}
	if lease.State != spec.LeaseActive {
		if lease.ReleasedBy != nil && *lease.ReleasedBy == eventID {
			return nil
		}
		return errors.New("genesis: a closed lease cannot be released again")
	}
	lease.State = spec.LeaseReleased
	lease.ReleasedAt = &position
	lease.ReleasedBy = &eventID
	s.leases[leaseID] = lease
	delete(s.activeLeaseByRoot, lease.ContinuityRoot)
	return nil
}

// Snapshot returns a detached copy: prospective checkpoint rendering stages
// its effects here, and the kernel hands this out in place of the living
// store, so that a writer reached through it moves nothing the ledger holds.
func (s *SubjectStore) Snapshot() *SubjectStore {
	s.seal.Lock()
	defer s.seal.Unlock()
	copy := NewSubjectStore()
	for key, value := range s.subjects {
		copy.subjects[key] = value
	}
	for key, value := range s.incarnations {
		copy.incarnations[key] = value
	}
	for key, value := range s.leases {
		copy.leases[key] = ownedLease(value)
	}
	for key, value := range s.activeLeaseByRoot {
		copy.activeLeaseByRoot[key] = value
	}
	return copy
}

// Subject returns an owned echo of one subject record.
func (s *SubjectStore) Subject(selfID spec.SelfID) (spec.Subject, error) {
	s.seal.Lock()
	defer s.seal.Unlock()
	subject, present := s.subjects[selfID]
	if !present {
		return spec.Subject{}, errors.New("genesis: no such subject")
	}
	return ownedSubject(subject), nil
}

// Incarnation returns an owned echo of one incarnation record.
func (s *SubjectStore) Incarnation(incarnationID spec.IncarnationID) (spec.Incarnation, error) {
	s.seal.Lock()
	defer s.seal.Unlock()
	incarnation, present := s.incarnations[incarnationID]
	if !present {
		return spec.Incarnation{}, errors.New("genesis: no such incarnation")
	}
	return ownedIncarnation(incarnation), nil
}

// Lease returns an owned echo of one lease record.
func (s *SubjectStore) Lease(leaseID spec.LeaseID) (spec.IncarnationLease, error) {
	s.seal.Lock()
	defer s.seal.Unlock()
	lease, present := s.leases[leaseID]
	if !present {
		return spec.IncarnationLease{}, ErrLeaseUnknown
	}
	return ownedLease(lease), nil
}

// LeaseForRoot answers the active lease held by one continuity root.
func (s *SubjectStore) LeaseForRoot(root spec.ContinuityRoot) (spec.IncarnationLease, error) {
	s.seal.Lock()
	defer s.seal.Unlock()
	leaseID, held := s.activeLeaseByRoot[root]
	if !held {
		return spec.IncarnationLease{}, ErrNoLease
	}
	return ownedLease(s.leases[leaseID]), nil
}

// Checkpoint renders the three surfaces in one deterministic canonical form.
func (s *SubjectStore) Checkpoint() ([]byte, error) {
	s.seal.Lock()
	defer s.seal.Unlock()
	subjects := make([]spec.Subject, 0, len(s.subjects))
	for _, subject := range s.subjects {
		subjects = append(subjects, ownedSubject(subject))
	}
	sort.Slice(subjects, func(i, j int) bool { return subjects[i].SelfID < subjects[j].SelfID })
	incarnations := make([]spec.Incarnation, 0, len(s.incarnations))
	for _, incarnation := range s.incarnations {
		incarnations = append(incarnations, ownedIncarnation(incarnation))
	}
	sort.Slice(incarnations, func(i, j int) bool { return incarnations[i].IncarnationID < incarnations[j].IncarnationID })
	leases := make([]spec.IncarnationLease, 0, len(s.leases))
	for _, lease := range s.leases {
		leases = append(leases, ownedLease(lease))
	}
	sort.Slice(leases, func(i, j int) bool { return leases[i].LeaseID < leases[j].LeaseID })
	return spec.CanonicalBytes(map[string]any{
		"subjects": subjects, "incarnations": incarnations, "leases": leases,
	})
}

func ownedSubject(subject spec.Subject) spec.Subject { return subject }

func ownedIncarnation(incarnation spec.Incarnation) spec.Incarnation { return incarnation }

func ownedLease(lease spec.IncarnationLease) spec.IncarnationLease {
	owned := lease
	if lease.ReleasedAt != nil {
		position := *lease.ReleasedAt
		owned.ReleasedAt = &position
	}
	if lease.ReleasedBy != nil {
		eventID := *lease.ReleasedBy
		owned.ReleasedBy = &eventID
	}
	return owned
}
