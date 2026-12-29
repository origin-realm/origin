// Package kernel is the sole authoritative composition path for a Realm world.
// It owns the summoned constitution, State, and CHRONOS ledger together; callers
// receive no raw component and cannot reorder inscription and mutation.
package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

var (
	ErrUnconsecrated = errors.New("kernel: the world is not consecrated")
	ErrPoisoned      = errors.New("kernel: authority stopped after a failed write")
	ErrRunSealed     = errors.New("kernel: the run is sealed against further mutation")

	// ErrForeignDeed refuses an event-addressed asking whose deed belongs to
	// another run or another aion. A shared stone may bear both, and this
	// runtime's authority answers only for its own run under its own scripture.
	ErrForeignDeed = errors.New("kernel: the deed belongs to another run or aion")
)

// Kernel owns one run's complete authority boundary.
type Kernel struct {
	seal sync.Mutex

	// The runtime and kernel seals can both lead to this derived cache.
	// It never acquires either seal, only the retained stone's read lock.
	historyMu sync.Mutex
	history   historyIndex

	realm    *genesis.SummonedRealm
	state    *genesis.State
	stone    *chronos.Ledger
	subjects *genesis.SubjectStore
	run      spec.RunID

	checkpointEnvelope  *checkpointEnvelopeEncoder
	checkpointRules     checkpointRules
	checkpointRulesSeal spec.Hash

	consecrated bool
	poisoned    bool
	genesis     spec.InscriptionReceipt
	roots       *genesis.Attestation
	admissions  map[string]admissionState

	// entropyBase is the inherited stream position a replay restores from
	// a descendant's carved genesis — the lots the stone had drawn before
	// this run's first light. The checkpoint envelope adds it to the
	// draws its own stone holds, so the seal a segment replay computes is
	// the seal the living run carved.
	entropyBase uint64
	// positionBase is the inherited ledger offset a segment replay
	// restores from the same genesis — how many deeds already stood on
	// the shared stone before this run's first light. Live descendants
	// write on that stone and keep the base at zero; only a segment
	// replay, which holds the child's deeds alone, adds it back so a
	// lease acquired after the heal names the same position both ways.
	positionBase uint64
}

// New mounts an empty run against one already-summoned and sealed realm.
func New(realm *genesis.SummonedRealm, run spec.RunID) (*Kernel, error) {
	if realm == nil {
		return nil, errors.New("kernel: no summoned realm")
	}
	if run == "" {
		return nil, errors.New("kernel: no run identity")
	}
	return newOnStone(realm, run, chronos.NewAionLedger(kernelReferee{realm: realm}))
}

// newOnStone mounts one kernel's authority over a stone the caller chose —
// a persistent ledger raised from the journal, or a fresh one — so a run
// may outlive its process.
func newOnStone(realm *genesis.SummonedRealm, run spec.RunID, stone *chronos.Ledger) (*Kernel, error) {
	if stone == nil {
		return nil, errors.New("kernel: no stone")
	}
	state, err := genesis.OpenState(realm, stone)
	if err != nil {
		return nil, err
	}
	stone.MountReferee(kernelReferee{realm: realm, state: state})
	admitted := *realm
	return &Kernel{
		realm:               realm,
		state:               state,
		stone:               stone,
		subjects:            genesis.NewSubjectStore(),
		run:                 run,
		checkpointEnvelope:  newCheckpointEnvelopeEncoder(),
		checkpointRules:     checkpointRulesFromRealm(admitted.Realm()),
		checkpointRulesSeal: admitted.ContentHash(),
		admissions:          make(map[string]admissionState),
	}, nil
}

// Consecrate carves the one declared genesis deed, then lays the realm's exact
// initial facts into State on the authority of the resulting receipt.
func (k *Kernel) Consecrate(deed chronos.AionDecree) (spec.InscriptionReceipt, error) {
	return k.consecrate(deed, nil)
}

func (k *Kernel) consecrate(deed chronos.AionDecree, expected *chronos.FirstLightRevision) (spec.InscriptionReceipt, error) {
	k.seal.Lock()
	defer k.seal.Unlock()

	if k.poisoned {
		return spec.InscriptionReceipt{}, ErrPoisoned
	}
	if k.consecrated {
		return spec.InscriptionReceipt{}, errors.New("kernel: genesis is already consecrated")
	}
	checkpoint := k.realm.GenesisCheckpoint()
	facts := k.realm.InitialFacts()
	if deed.Event.RunID != k.run || deed.Event.AionContentHash != k.realm.ContentHash() {
		return spec.InscriptionReceipt{}, errors.New("kernel: genesis belongs to another run or scripture")
	}
	if deed.Event.WorldTime != checkpoint.At {
		return spec.InscriptionReceipt{}, fmt.Errorf(
			"kernel: genesis stands at moment %d where the checkpoint stands at %d",
			deed.Event.WorldTime, checkpoint.At)
	}
	if deed.Event.Origin != spec.OriginAdministrative || deed.Event.Type != "administration.genesis" {
		return spec.InscriptionReceipt{}, errors.New(
			"kernel: genesis must be the administrative genesis event")
	}
	if len(deed.Event.CausalParents) != 0 || len(deed.Read) != 0 {
		return spec.InscriptionReceipt{}, errors.New("kernel: genesis may name no parent or read")
	}
	if deed.Entropy != nil {
		return spec.InscriptionReceipt{}, errors.New("kernel: genesis may consume no entropy")
	}
	// A descendant's genesis seals the same facts under its own derived
	// identity, so its state hash differs from the declared checkpoint's,
	// and its first light stands where the shared stone's streams had
	// drawn — not at zero. The replay's checkpoint comparison pins the
	// descendant's seal and standing. The identity itself is the marker
	// of the difference.
	descendant := deed.Event.EventID != spec.EventID(checkpoint.Ref)
	if deed.Checkpoint == nil ||
		(!descendant && deed.Checkpoint.StateHash != checkpoint.StateHash) ||
		deed.Checkpoint.EventID != deed.Event.EventID ||
		deed.Checkpoint.WorldTime != checkpoint.At ||
		(!descendant && deed.Checkpoint.EntropyPosition != 0) {
		return spec.InscriptionReceipt{}, errors.New("kernel: genesis deed bears no exact state checkpoint")
	}
	if deed.Event.PrevStateHash != "" && deed.Event.PrevStateHash != genesis.EmptyStateSeal {
		return spec.InscriptionReceipt{}, errors.New("kernel: genesis names a prior state other than the unborn world")
	}
	if err := exactWrites(deed.Wrote, facts); err != nil {
		return spec.InscriptionReceipt{}, err
	}
	if err := k.state.ValidateWrites(deed.Event.EventID, deed.Event.WorldTime, facts); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}

	var receipt spec.InscriptionReceipt
	var err error
	if expected == nil {
		receipt, err = k.stone.InscribeLiveDeedWithReceipt(deed)
	} else {
		receipt, err = k.stone.InscribeLiveDeedAtRevision(deed, *expected)
	}
	if err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	// The first light of a fresh stone stands at position 1. A descendant's
	// first light follows its parent's deeds, wherever they end.
	if receipt.LedgerPosition != 1 && deed.Event.EventID == spec.EventID(checkpoint.Ref) {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: genesis was carved at position %d",
			ErrPoisoned, receipt.LedgerPosition)
	}
	if err := k.stone.VerifyReceipt(receipt); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err := k.state.Consecrate(receipt, checkpoint, facts); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err := k.seedDeclaredResidents(receipt.EventID); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}

	k.consecrated = true
	k.genesis = receipt
	return receipt, nil
}

// seedDeclaredResidents records the genesis-declared standings as subjects and
// incarnations founded by the genesis event. A declared standing grants no
// lease: the root holds none until an admission acquires one. The continuity
// root derives deterministically from the self identity.
func (k *Kernel) seedDeclaredResidents(genesisEvent spec.EventID) error {
	realm := k.realm.Realm()
	for _, resident := range realm.Genesis.Residents {
		root := spec.ContinuityRoot("root." + string(resident.SelfID))
		subject := spec.Subject{
			SelfID: resident.SelfID, ContinuityRoot: root, MindEpochID: resident.MindEpochID,
			MemoryLineage: spec.AncestryRef{
				RootHash:    spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
				HeadHash:    spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
				MindEpochID: resident.MindEpochID, SchemaVersion: "1.0.0",
			},
			CreatedBy: genesisEvent,
		}
		if err := k.subjects.ApplySubject(genesisEvent, subject); err != nil {
			return fmt.Errorf("kernel: declared resident %q refused: %w", resident.SelfID, err)
		}
		location := spec.LocationID("")
		for _, entity := range realm.Genesis.InitialEntities {
			if entity.EntityID == resident.EntityID {
				location = entity.Location
			}
		}
		incarnation := spec.Incarnation{
			IncarnationID: resident.IncarnationID, SelfID: resident.SelfID,
			AionID: realm.Identity.AionID, BodyID: spec.BodyID(resident.EntityID),
			LifeState: spec.LifeState(realm.Lifecycle.InitialState),
			Location:  location, MindEpochID: resident.MindEpochID,
			CreatedBy: genesisEvent,
		}
		if err := k.subjects.ApplyIncarnation(genesisEvent, incarnation); err != nil {
			return fmt.Errorf("kernel: declared resident %q refused: %w", resident.SelfID, err)
		}
	}
	return nil
}

// Apply validates one complete transition, carves it, verifies the receipt, and
// only then mutates State. Any failure in the write path fail-stops the Kernel.
func (k *Kernel) Apply(deed chronos.AionDecree, writes map[string]any) (spec.InscriptionReceipt, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	return k.apply(deed, writes, false, nil)
}

// applyResolved is the private commit seam used by the declared executor. It
// admits a checkpoint only after recomputing the prospective canonical state.
func (k *Kernel) applyResolved(deed chronos.AionDecree, writes map[string]any, effects *subjectEffects) (spec.InscriptionReceipt, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	return k.apply(deed, writes, true, effects)
}

func (k *Kernel) apply(
	deed chronos.AionDecree,
	writes map[string]any,
	resolved bool,
	effects *subjectEffects,
) (spec.InscriptionReceipt, error) {
	if k.poisoned {
		return spec.InscriptionReceipt{}, ErrPoisoned
	}
	if !k.consecrated {
		return spec.InscriptionReceipt{}, ErrUnconsecrated
	}
	if k.runSealed() {
		return spec.InscriptionReceipt{}, ErrRunSealed
	}
	if deed.Event.RunID != k.run {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: deed belongs to run %s, not %s",
			ErrPoisoned, deed.Event.RunID, k.run)
	}
	if deed.Event.AionContentHash != k.realm.ContentHash() {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: deed names foreign scripture", ErrPoisoned)
	}
	if err := k.checkPrevState(deed, resolved); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if !resolved && deed.Entropy != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf(
			"%w: entropy references are issued only by the declared arbiter", ErrPoisoned)
	}
	if deed.Checkpoint != nil && !resolved {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf(
			"%w: ordinary checkpoints are issued only by the declared executor", ErrPoisoned)
	}
	if !resolved && executorIssuedType(deed.Event.Type) {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf(
			"%w: event type %q is issued only by the declared executor", ErrPoisoned, deed.Event.Type)
	}
	residentWillRoot := resolved && deed.Event.Type == "prayer.resident-will" &&
		deed.Event.Origin == spec.OriginResidentWill && deed.Cause == "" &&
		len(deed.Read) == 0 && len(deed.Wrote) == 0 && len(writes) == 0 && deed.Entropy == nil
	if len(deed.Event.CausalParents) == 0 && !residentWillRoot {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf(
			"%w: deed %s has no causal path to the attested genesis",
			ErrPoisoned, deed.Event.EventID)
	}
	if err := exactWrites(deed.Wrote, writes); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err := k.groundReads(deed); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err := k.verifyEntropy(deed); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	admission := prospectiveAdmission(effects)
	if err := k.state.ValidateWritesConsidering(deed.Event.EventID, deed.Event.WorldTime, writes, admission); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if resolved {
		if deed.Checkpoint == nil {
			k.poisoned = true
			return spec.InscriptionReceipt{}, fmt.Errorf("%w: resolved deed bears no checkpoint", ErrPoisoned)
		}
		_, prospective, expectedEntropy, err := k.stageResolvedCheckpoint(deed, writes, effects)
		if err != nil {
			k.poisoned = true
			return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
		}
		if deed.Checkpoint.EventID != deed.Event.EventID ||
			deed.Checkpoint.WorldTime != deed.Event.WorldTime ||
			deed.Checkpoint.StateHash != prospective {
			k.poisoned = true
			return spec.InscriptionReceipt{}, fmt.Errorf("%w: resolved checkpoint does not seal prospective state", ErrPoisoned)
		}
		if deed.Checkpoint.EntropyPosition != expectedEntropy {
			k.poisoned = true
			return spec.InscriptionReceipt{}, fmt.Errorf(
				"%w: checkpoint entropy position is %d where %d accepted draws would stand",
				ErrPoisoned, deed.Checkpoint.EntropyPosition, expectedEntropy)
		}
	}

	receipt, err := k.inscribeUnderAdmission(deed, admission)
	if err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err := k.stone.VerifyReceipt(receipt); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if admission != nil {
		if err := k.state.AdmitBody(admission.Entity, admission.Archetype); err != nil {
			k.poisoned = true
			return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
		}
	}
	if err := k.state.ApplyReceipt(receipt, writes); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err := k.applySubjectEffects(effects, deed.Event.EventID, spec.LedgerPosition(k.positionBase)+receipt.LedgerPosition); err != nil {
		k.poisoned = true
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	k.roots = nil
	return receipt, nil
}

// inscribeUnderAdmission attests the prospective body for exactly one
// inscribe, as an argument, not as a swap of the stone's referee. The
// mounted surface stays narrow for every other caller of the same stone.
func (k *Kernel) inscribeUnderAdmission(
	deed chronos.AionDecree,
	admission *genesis.ProspectiveAdmission,
) (spec.InscriptionReceipt, error) {
	if admission == nil {
		return k.stone.InscribeDeedWithReceipt(deed)
	}
	overlay := kernelReferee{realm: k.realm, state: k.state, prospective: admission}
	return k.stone.InscribeDeedWithReceiptConsidering(deed, overlay)
}

// RecordAdmission remembers one adjudicated admission so an idempotent retry
// recovers the recorded decision.
func (k *Kernel) RecordAdmission(requestID string, decision spec.AdmissionDecision) {
	k.seal.Lock()
	defer k.seal.Unlock()
	k.admissions[requestID] = admissionState{decision: cloneAdmissionDecision(decision)}
}

// RecordedAdmission answers the recorded decision for one request.
func (k *Kernel) RecordedAdmission(requestID string) (spec.AdmissionDecision, bool) {
	k.seal.Lock()
	defer k.seal.Unlock()
	state, present := k.admissions[requestID]
	return cloneAdmissionDecision(state.decision), present
}

// cloneAdmissionDecision detaches the retained answer from both its caller and
// readers. A lease can itself carry pointers to its release evidence.
func cloneAdmissionDecision(decision spec.AdmissionDecision) spec.AdmissionDecision {
	if decision.DestinationIncarnation != nil {
		incarnation := *decision.DestinationIncarnation
		decision.DestinationIncarnation = &incarnation
	}
	if decision.Lease != nil {
		lease := *decision.Lease
		if lease.ReleasedAt != nil {
			releasedAt := *lease.ReleasedAt
			lease.ReleasedAt = &releasedAt
		}
		if lease.ReleasedBy != nil {
			releasedBy := *lease.ReleasedBy
			lease.ReleasedBy = &releasedBy
		}
		decision.Lease = &lease
	}
	if decision.MindEpochID != nil {
		epoch := *decision.MindEpochID
		decision.MindEpochID = &epoch
	}
	return decision
}

// Subjects answers a detached copy of the authoritative subject records. The
// store bears exported writers, so handing out the living one would open a
// path into world truth that carves no deed and asks no law.
func (k *Kernel) Subjects() *genesis.SubjectStore {
	return k.subjects.Snapshot()
}

// executorIssuedType names every event type the declared executor may issue.
// The raw Apply path refuses the whole vocabulary: a caller who forges one of
// these types would otherwise claim law provenance for writes no law
// adjudicated. Any new executor type must be named here in the same change
// that introduces it.
func executorIssuedType(eventType string) bool {
	switch eventType {
	case "denied", "terminal", "granted", "law.effect", "checkpoint", "administration.genesis",
		"entropy.drawn",
		"materialization.causal-demanded", "materialization.detail-committed",
		"materialization.refinement-proved", "materialization.activated":
		return true
	}
	return strings.HasPrefix(eventType, "prayer.")
}

func (k *Kernel) groundReads(deed chronos.AionDecree) error {
	parents := make(map[spec.EventID]struct{}, len(deed.Event.CausalParents))
	for _, parent := range deed.Event.CausalParents {
		parents[parent] = struct{}{}
	}
	for _, path := range deed.Read {
		if path == "world.time" || path == spec.SubjectSelfIDPath || path == spec.SubjectIncarnationIDPath {
			if _, grounded := parents[k.genesis.EventID]; !grounded {
				return fmt.Errorf("kernel: deed %s reads %s from genesis %s, which is not a direct parent",
					deed.Event.EventID, path, k.genesis.EventID)
			}
			continue
		}
		address, err := genesis.ParseAddress(path)
		if err != nil {
			return err
		}
		writer, err := k.state.WriterAt(address)
		if err != nil {
			return fmt.Errorf("kernel: deed %s reads %s before any event wrote it",
				deed.Event.EventID, address.Path())
		}
		if _, grounded := parents[writer]; !grounded {
			return fmt.Errorf("kernel: deed %s reads %s from actual writer %s, which is not a direct parent",
				deed.Event.EventID, address.Path(), writer)
		}
	}
	return nil
}

// checkPrevState refuses a deed whose declared prior state disagrees with
// the state the authority actually held: the seal of the last carved deed's
// checkpoint, or the seal of the unborn world for the first light. A deed
// that named another seal would be claiming a history that never stood, and
// the claim must not become the history. An executor-resolved deed must
// name its prior state; an omission there is the same forgery wearing an
// empty face.
func (k *Kernel) checkPrevState(deed chronos.AionDecree, resolved bool) error {
	if deed.Event.PrevStateHash == "" {
		if resolved {
			return fmt.Errorf("kernel: resolved deed %s names no prior state", deed.Event.EventID)
		}
		return nil
	}
	expected := genesis.EmptyStateSeal
	if head, carved := k.stone.HeadDeed(); carved && head.Checkpoint != nil {
		expected = head.Checkpoint.StateHash
	}
	if deed.Event.PrevStateHash != expected {
		return fmt.Errorf("kernel: deed %s declares prior state %s where the stone held %s",
			deed.Event.EventID, deed.Event.PrevStateHash, expected)
	}
	return nil
}

// verifyEntropy binds the two halves of one draw to each other. An
// entropy.drawn audit must bear a complete lot naming its consumer, and
// nothing else; a deed naming an audit must name one carved before it,
// standing among its causal parents, consumed by it alone.
func (k *Kernel) verifyEntropy(deed chronos.AionDecree) error {
	if deed.Event.Type == "entropy.drawn" {
		if deed.Entropy != nil {
			return fmt.Errorf("kernel: audit %s bears an entropy reference of its own", deed.Event.EventID)
		}
		if deed.Cause == "" {
			return fmt.Errorf("kernel: audit %s has no prayer cause", deed.Event.EventID)
		}
		var payload spec.EntropyDrawnEvent
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			return fmt.Errorf("kernel: audit %s carries no entropy payload: %w", deed.Event.EventID, err)
		}
		if err := payload.Sanctify(); err != nil {
			return fmt.Errorf("kernel: audit %s: %w", deed.Event.EventID, err)
		}
		if payload.Lot.Request.RunID != deed.Event.RunID {
			return fmt.Errorf("kernel: audit %s names run %s", deed.Event.EventID, payload.Lot.Request.RunID)
		}
		// The audit names the one consumer its own derivation yields; a
		// consumer the derivation would never produce is a dangling audit, a
		// lot carved for an effect that cannot exist.
		derived, err := k.derivedAuditConsumer(deed)
		if err != nil {
			return err
		}
		if payload.ConsumedBy != derived {
			return fmt.Errorf("kernel: audit %s names a dangling consumer %s where the derivation yields %s",
				deed.Event.EventID, payload.ConsumedBy, derived)
		}
		return nil
	}
	if deed.Entropy == nil {
		return nil
	}
	auditID := *deed.Entropy
	carved, found := k.stone.CarvedDeed(auditID)
	if !found {
		return fmt.Errorf("kernel: deed %s names entropy audit %s, which is not carved",
			deed.Event.EventID, auditID)
	}
	if carved.Event.Type != "entropy.drawn" {
		return fmt.Errorf("kernel: deed %s names %s, which is a %s",
			deed.Event.EventID, auditID, carved.Event.Type)
	}
	var payload spec.EntropyDrawnEvent
	if err := json.Unmarshal(carved.Event.Payload, &payload); err != nil {
		return fmt.Errorf("kernel: audit %s carries no entropy payload: %w", auditID, err)
	}
	if err := payload.Sanctify(); err != nil {
		return fmt.Errorf("kernel: audit %s: %w", auditID, err)
	}
	// The audit names exactly one consumer; a deed that is not the one named
	// is refused here, so no second deed can consume the same draw.
	if payload.ConsumedBy != deed.Event.EventID {
		return fmt.Errorf("kernel: deed %s consumes audit %s, which names consumer %s",
			deed.Event.EventID, auditID, payload.ConsumedBy)
	}
	for _, parent := range deed.Event.CausalParents {
		if parent == auditID {
			return nil
		}
	}
	return fmt.Errorf("kernel: deed %s consumes audit %s without naming it among its causal parents",
		deed.Event.EventID, auditID)
}

// derivedAuditConsumer derives the consumer an entropy.drawn audit must name.
// A law's audit names the granted effect its carved parents and prayer yield;
// a materialization demand's audit names the detail that follows it in the
// demand chain. A consumer neither derivation yields is a dangling audit.
func (k *Kernel) derivedAuditConsumer(deed chronos.AionDecree) (spec.EventID, error) {
	causeDeed, err := k.stone.RecallDeed(deed.Cause)
	if err != nil {
		return "", fmt.Errorf("kernel: audit %s: %w", deed.Event.EventID, err)
	}
	var causePayload struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if err := json.Unmarshal(causeDeed.Event.Payload, &causePayload); err != nil {
		return "", fmt.Errorf("kernel: audit %s: its cause carries no prayer: %w", deed.Event.EventID, err)
	}
	prayer := causePayload.Prayer
	if prayer.IntentID == "" {
		return "", fmt.Errorf("kernel: audit %s: its cause prayer names no intent", deed.Event.EventID)
	}
	if causeDeed.Event.Type == materializationDemanded {
		var demandPayload struct {
			RegionID string `json:"region_id"`
		}
		if err := json.Unmarshal(causeDeed.Event.Payload, &demandPayload); err != nil {
			return "", fmt.Errorf("kernel: audit %s: its demand carries no region: %w", deed.Event.EventID, err)
		}
		return DeriveEventID(k.run, []spec.EventID{deed.Event.EventID}, prayer.IntentID,
			materializationDetailed, demandPayload.RegionID, prayer.RequestedAt)
	}
	if prayer.VerbID == "" {
		return "", fmt.Errorf("kernel: audit %s: its cause prayer names no verb", deed.Event.EventID)
	}
	parents := append(append([]spec.EventID(nil), deed.Event.CausalParents...), deed.Event.EventID)
	return DeriveEventID(k.run, groundedParents(parents, k.genesis.EventID),
		prayer.IntentID, "granted", string(prayer.VerbID), prayer.RequestedAt)
}

// runSealed answers whether a terminal outcome has ever been carved on this
// run's stone — by this run, or by any other run sharing that stone. The scope
// is the stone and not the run: the answer is read as a retained-type
// observation, and nothing here filters by run.
func (k *Kernel) runSealed() bool {
	return k.stone.HasDeedType("terminal")
}

// AttestRoots returns the roots Kernel itself can prove. At Phase 2.5 that set
// begins with exactly the receipt-backed genesis event.
func (k *Kernel) AttestRoots() (*genesis.Attestation, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	return k.attestRoots()
}

func (k *Kernel) attestRoots() (*genesis.Attestation, error) {
	if k.poisoned {
		return nil, ErrPoisoned
	}
	if !k.consecrated {
		return nil, ErrUnconsecrated
	}
	checkpoint := k.realm.GenesisCheckpoint()
	claims := map[spec.EventID]spec.CausalRoot{
		k.genesis.EventID: {
			EventID: k.genesis.EventID, Class: spec.RootGenesis,
			Provenance: checkpoint.Ref,
		},
	}
	if err := k.residentRootClaims(claims); err != nil {
		return nil, err
	}
	attested, err := k.realm.Attest(claims, k.stone)
	if err != nil {
		return nil, err
	}
	k.roots = attested
	return attested, nil
}

// AskWhy answers through the Kernel's own attested authority.
func (k *Kernel) AskWhy(fact string, position spec.LedgerPosition) (*chronos.Why, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	roots, err := k.attestRoots()
	if err != nil {
		return nil, err
	}
	return k.stone.AskWhy(fact, position, roots)
}

// WhyEvent answers one recorded denial through the Kernel's own attested
// authority. It reuses attestRoots unchanged, so the roots the closure ends at
// are the same roots AskWhy proves, and it refuses a deed the runtime does not
// own: another run's deed on a shared stone, or a deed carved under another
// aion, is history but not this authority's answer.
func (k *Kernel) WhyEvent(event spec.EventID) (*chronos.DeedWhy, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	roots, err := k.attestRoots()
	if err != nil {
		return nil, err
	}
	answer, err := k.stone.WhyEvent(event, roots)
	if err != nil {
		return nil, err
	}
	if answer.Deed.Event.RunID != k.run ||
		answer.Deed.Event.AionContentHash != k.realm.ContentHash() {
		return nil, fmt.Errorf("%w: %s is carved by run %q under %s",
			ErrForeignDeed, event, answer.Deed.Event.RunID, answer.Deed.Event.AionContentHash)
	}
	return answer, nil
}

// Behold returns a State echo, never the State itself.
func (k *Kernel) Behold(path string) (genesis.Fact, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	if k.poisoned {
		return genesis.Fact{}, ErrPoisoned
	}
	if !k.consecrated {
		return genesis.Fact{}, ErrUnconsecrated
	}
	address, err := genesis.ParseAddress(path)
	if err != nil {
		return genesis.Fact{}, err
	}
	return k.state.Behold(address)
}

// Checkpoint returns canonical State bytes and seal as owned values.
func (k *Kernel) Checkpoint() ([]byte, spec.Hash, error) {
	k.seal.Lock()
	defer k.seal.Unlock()
	if k.poisoned {
		return nil, "", ErrPoisoned
	}
	if !k.consecrated {
		return nil, "", ErrUnconsecrated
	}
	return k.committedCheckpoint()
}

func exactWrites(declared []string, writes map[string]any) error {
	expected := append([]string(nil), declared...)
	sort.Strings(expected)
	offered := make([]string, 0, len(writes))
	for path := range writes {
		offered = append(offered, path)
	}
	sort.Strings(offered)
	if len(expected) != len(offered) {
		return fmt.Errorf("kernel: deed declares %d writes where %d values were offered",
			len(expected), len(offered))
	}
	for index := range expected {
		if expected[index] != offered[index] {
			return fmt.Errorf("kernel: deed write set does not equal the offered writes")
		}
	}
	return nil
}
