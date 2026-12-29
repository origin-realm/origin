package genesis

// This file holds the authoritative state of a summoned aion, and it holds it
// alone. Every value within is owned by the store: it entered as a canonical
// copy and it leaves as an echo. No caller ever receives a reference into the
// authority, and so no caller can change what is true without an event.
//
// The legacy firmament in sovereign.go promises less. Its Behold hands out the
// living being; a reader who writes through that pointer rewrites history with
// no decree to answer for it, and the ledger records nothing, because nothing
// was decreed. That store is left standing — legacy behaviour is protected by
// its own tests — and this one is built beside it, to be the authority the
// closure slice proves. Two stores is a cost paid deliberately and for one
// phase; the invariant is never split between them, because the aion-mode
// runtime reads this one only.
//
// Three promises, in the order a reader should doubt them:
//
//  1. Owned inputs. A value handed to the store is canonically copied at the
//     threshold. The caller may keep and mutate its own copy forever; the
//     store's copy is unreachable from outside.
//  2. Echoed outputs. A value read from the store is a fresh copy. Mutating an
//     echo is legal, harmless, and invisible to every later reader.
//  3. Sealed bytes. The store renders to canonical bytes and one digest, by the
//     same rite that seals scripture, so two runtimes may compare one number
//     and know whether they agree about the world.
//
// A fact is addressed by (subject, component, position) and answers with the
// event that wrote it. The writer travels with the value because a value whose
// cause cannot be named is not evidence of anything: the kernel unions the
// causes it read into the effect it writes, and the ledger can then be asked
// why until it reaches a root.

import (
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/origin-realm/origin/proto/spec"
)

// Errors the store raises. Each names a refusal, never a repair: a store that
// guesses what a malformed address meant would be a store that cannot be
// replayed.
var (
	// ErrNoSuchFact is answered when a fact was never written. Absence is not
	// the zero value; a reader must be able to tell "nothing wrote this" from
	// "something wrote nothing here", or a decayed fact and an unwritten one
	// become the same fact.
	ErrNoSuchFact = errors.New("state: no such fact")

	// ErrUnwitnessedWrite refuses a write that names no writing event. An
	// authoritative value with no cause cannot be traced to a root, and the
	// closure the ledger promises would be broken at the moment of writing
	// rather than at the moment of asking.
	ErrUnwitnessedWrite = errors.New("state: write names no writer")

	// ErrUndeclaredFact refuses an address the summoned aion never declared.
	ErrUndeclaredFact = errors.New("state: address is not declared")

	// ErrInvalidFact refuses a value outside its declared component form.
	ErrInvalidFact = errors.New("state: value violates its component declaration")

	// ErrInvalidReceipt refuses a claimed inscription that cannot be reconciled
	// with the aion or the writes it purports to authorize.
	ErrInvalidReceipt = errors.New("state: inscription receipt is not authoritative")
)

// Address names one addressable fact. The declared grammar admits exactly
// three shapes, and the store keys itself by the canonical text of them:
//
//	entities.<entity_id>.<component_id>
//	subject.<component_id>
//	intent.<component_id>
//
// There is no fourth shape and no position segment: the aion addresses a
// component whole, and the moment a fact was written is carried by the fact,
// not by its address. Holding the canonical text as the key is what makes two
// spellings of one address one place rather than two.
type Address struct {
	canonical string
}

// ParseAddress reads one declared path into an address, normalising it exactly
// as the summoning did. A path that is not an address is refused here rather
// than admitted as a novel key.
func ParseAddress(path string) (Address, error) {
	canonical, err := spec.CanonicalAddress(path)
	if err != nil {
		return Address{}, fmt.Errorf("state: %q: %w", path, err)
	}
	return Address{canonical: canonical}, nil
}

// Path renders the address as its canonical declared text.
func (a Address) Path() string { return a.canonical }

// Subject names the bearer the address speaks of: an entity id, or a role.
func (a Address) Subject() string { return spec.AddressRoot(a.canonical) }

// Fact is one attributed value read: the value as the store holds it,
// together with the event that wrote it.
type Fact struct {
	// Value is an echo. Mutating it changes nothing that is true.
	Value any

	// Writer names the event that last wrote this fact. Genesis facts name the
	// genesis event that carried the checkpoint into the ledger; it is never empty.
	Writer spec.EventID

	// Moment is the world time at which the writing event stood. World time is
	// authoritative and belongs in the checkpoint; the ledger's own position is
	// a property of the record, not of the fact.
	Moment spec.WorldMoment
}

// State is the authoritative store of one aion's facts.
//
// The zero value is not usable; a store is opened against a summoned realm, so
// that every address can be checked against what the aion declared.
type State struct {
	// seal guards the facts. The store's promise is that truth changes only by
	// an event, and a promise about what may change is empty without one about
	// who may change it at once: two goroutines writing one address would leave
	// the map itself corrupt, and a reader rendering a checkpoint mid-write would
	// seal a state that never existed. The kernel is single-threaded today, which
	// is exactly why the guard belongs here now — an unguarded store is correct
	// until the first driver runs beside a passage, and then wrong in a way that
	// appears as an unreproducible seal.
	seal sync.RWMutex

	// catalog is an owned snapshot of the aion's address and component forms.
	catalog spec.SemanticFieldCatalog

	// genesisCheckpoint and initialFacts are owned snapshots. The SummonedRealm
	// handed to OpenState may be discarded immediately; no later caller-held
	// object can move this store's authority boundary.
	genesisCheckpoint spec.GenesisCheckpoint
	initialFacts      map[string]any
	contentHash       spec.Hash

	// receipts is the stone this State is mounted behind. A self-sealed receipt
	// is only a claim until this authority confirms the corresponding deed was
	// actually carved.
	receipts ReceiptAuthority

	// facts holds every written fact by canonical address. The values within
	// are owned: canonical copies made at the threshold, reachable from
	// nowhere else.
	facts map[Address]Fact

	// genesisWriter is the position-one deed every genesis fact answers to.
	genesisWriter spec.EventID

	// ontology and archetypes are owned snapshots of the aion's component and
	// archetype declarations, so an admission-created body can be validated
	// against the same forms the catalog was built from.
	ontology   map[spec.ComponentID]spec.ComponentDeclaration
	archetypes map[spec.ArchetypeID]spec.ArchetypeDeclaration

	// admittedBodies records every body an admission created, bound to the
	// archetype that declared it. A body not present here and not in the
	// catalog's genesis surface has no addressable component.
	admittedBodies map[spec.EntityID]spec.ArchetypeID
}

// ReceiptAuthority verifies a CHRONOS receipt against the stone that issued it.
// It is a composition seam, not an ambient capability: an independently opened
// State trusts the implementation its caller supplies. Only the State privately
// mounted by kernel.Kernel is authoritative for a World, because Kernel supplies
// its own aion-bound Ledger here and never exports either component.
type ReceiptAuthority interface {
	VerifyReceipt(spec.InscriptionReceipt) error
}

// OpenState opens an empty state component for one summoned aion. It becomes
// World authority only when privately composed by kernel.Kernel; direct callers
// define their own receipt trust boundary and cannot inject that State into a
// Kernel.
func OpenState(realm *SummonedRealm, offered ...ReceiptAuthority) (*State, error) {
	if realm == nil {
		return nil, errors.New("state: no summoned realm")
	}
	if len(offered) > 1 {
		return nil, errors.New("state: more than one receipt authority was offered")
	}
	var receipts ReceiptAuthority
	if len(offered) == 1 {
		receipts = offered[0]
	}
	state := &State{
		catalog:           realm.Catalog(),
		genesisCheckpoint: realm.GenesisCheckpoint(),
		initialFacts:      realm.InitialFacts(),
		contentHash:       realm.ContentHash(),
		receipts:          receipts,
		facts:             make(map[Address]Fact),
		ontology:          make(map[spec.ComponentID]spec.ComponentDeclaration),
		archetypes:        make(map[spec.ArchetypeID]spec.ArchetypeDeclaration),
		admittedBodies:    make(map[spec.EntityID]spec.ArchetypeID),
	}
	for _, component := range realm.Realm().Ontology.Components {
		state.ontology[component.ComponentID] = component
	}
	for _, archetype := range realm.Realm().Ontology.Archetypes {
		state.archetypes[archetype.ArchetypeID] = archetype
	}
	return state, nil
}

// RemountReceipts points a consecrated state at another stone. It asks only
// that a world already stands and that a stone was offered; it does not prove
// the surviving stone still describes the facts already held. Resume uses
// this after verification replay rebuilt those facts against a fresh
// in-memory ledger and confirmed the genesis receipt, so the next live
// inscription appends to the journal that survived the process. An
// unconsecrated state has nothing to join to a surviving stone.
func (s *State) RemountReceipts(authority ReceiptAuthority) error {
	if authority == nil {
		return errors.New("state: cannot remount a missing stone")
	}
	s.seal.Lock()
	defer s.seal.Unlock()
	if s.genesisWriter == "" {
		return errors.New("state: resume remounts only a consecrated world")
	}
	s.receipts = authority
	return nil
}

// AdmitBody declares one admission-created body under its archetype. The
// kernel calls it only after CHRONOS has verified the admission receipt, so
// a declared body cannot stand without its carved deed.
func (s *State) AdmitBody(entityID spec.EntityID, archetype spec.ArchetypeID) error {
	s.seal.Lock()
	defer s.seal.Unlock()
	if _, declared := s.archetypes[archetype]; !declared {
		return fmt.Errorf("%w: archetype %q is not declared", ErrUndeclaredFact, archetype)
	}
	if recorded, present := s.admittedBodies[entityID]; present {
		if recorded == archetype {
			return nil
		}
		return fmt.Errorf("%w: body %q is already admitted under %q", ErrUndeclaredFact, entityID, recorded)
	}
	s.admittedBodies[entityID] = archetype
	return nil
}

// ProspectiveAdmission names a body that will exist only after its
// admission deed is carved. Preview, write validation, and address
// attestation may consult it; the live catalog does not.
type ProspectiveAdmission struct {
	Entity    spec.EntityID
	Archetype spec.ArchetypeID
}

func extraBodies(admission *ProspectiveAdmission) map[spec.EntityID]spec.ArchetypeID {
	if admission == nil || admission.Entity == "" {
		return nil
	}
	return map[spec.EntityID]spec.ArchetypeID{admission.Entity: admission.Archetype}
}

// Consecrate seeds the store with the aion's declared genesis state, on the
// authority of one genesis event.
//
// Every fact needs a writer, and a genesis fact is no exception: the asking
// stops at genesis because the ledger attests that event a root, not because
// the fact declines to say who wrote it. So the caller names the event that
// carries the genesis into the stone, and these facts credit that event.
//
// The checkpoint reference is provenance, not event identity. The position-one
// receipt names the deed that actually entered this run, and the authored state
// seal binds every initial fact to that receipt's event id. A caller therefore
// cannot choose a writer merely by copying the checkpoint reference.
//
// Seeding is refused after any other write, so genesis cannot be used to forge a
// cause for a fact the world already holds.
func (s *State) Consecrate(receipt spec.InscriptionReceipt, checkpoint spec.GenesisCheckpoint, facts map[string]any) error {
	// One guard for the whole genesis: a world laid down fact by fact would let a
	// reader seal a checkpoint of a half-created world.
	s.seal.Lock()
	defer s.seal.Unlock()

	if len(s.facts) > 0 {
		return errors.New("state: genesis may not be laid upon a world already written")
	}
	if s.genesisWriter != "" {
		return errors.New("state: genesis already consecrated")
	}
	if err := receipt.Sanctify(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidReceipt, err)
	}
	if s.receipts == nil {
		return fmt.Errorf("%w: no stone is mounted behind this state", ErrInvalidReceipt)
	}
	if err := s.receipts.VerifyReceipt(receipt); err != nil {
		return fmt.Errorf("%w: stone refused receipt: %v", ErrInvalidReceipt, err)
	}
	// The first light of a fresh stone stands at position 1. A descendant's
	// first light follows its parent's deeds, wherever they end.
	if receipt.LedgerPosition != 1 && receipt.EventID == spec.EventID(checkpoint.Ref) {
		return fmt.Errorf("%w: genesis stands at ledger position %d, not 1",
			ErrInvalidReceipt, receipt.LedgerPosition)
	}
	if receipt.ContentHash != s.contentHash {
		return fmt.Errorf("%w: receipt names scripture %s where the state bears %s",
			ErrInvalidReceipt, receipt.ContentHash, s.contentHash)
	}
	if checkpoint != s.genesisCheckpoint {
		return fmt.Errorf("state: genesis checkpoint does not exactly match the summoned aion")
	}
	if receipt.WorldTime != checkpoint.At {
		return fmt.Errorf("%w: genesis receipt stands at moment %d where the checkpoint stands at %d",
			ErrInvalidReceipt, receipt.WorldTime, checkpoint.At)
	}
	if err := exactFactValues(facts, s.initialFacts); err != nil {
		return fmt.Errorf("state: genesis facts do not exactly match the summoned aion: %w", err)
	}
	if err := receiptCoversWrites(receipt, facts); err != nil {
		return err
	}

	// Inscribe facts into a temporary map so we can compute the seal before
	// committing to s.facts. This ensures transactional semantics: either the
	// whole consecration succeeds or nothing is written.
	tempFacts := make(map[Address]Fact)

	paths := make([]string, 0, len(facts))
	for path := range facts {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	for _, path := range paths {
		address, err := ParseAddress(path)
		if err != nil {
			return fmt.Errorf("state: genesis: %w", err)
		}
		if _, duplicate := tempFacts[address]; duplicate {
			return fmt.Errorf("state: genesis: address %q appears more than once after canonicalization",
				address.Path())
		}
		held, err := s.prepareFact(address, facts[path], receipt.EventID, checkpoint.At)
		if err != nil {
			return fmt.Errorf("state: genesis: %w", err)
		}
		tempFacts[address] = held
	}

	// Now compute what the seal WOULD be with these facts
	rendered := make(map[string]any, len(tempFacts))
	for address, held := range tempFacts {
		rendered[address.Path()] = map[string]any{
			"value":  held.Value,
			"writer": string(held.Writer),
			"moment": uint64(held.Moment),
		}
	}

	canonical, err := spec.CanonicalBytes(rendered)
	if err != nil {
		return fmt.Errorf("state: genesis: computing seal: %w", err)
	}
	computedSeal := spec.DigestOf(canonical)

	// The checkpoint's StateHash must match the digest of the consecrated
	// facts — except for a descendant's first light, which seals the same
	// facts under its own derived identity; its seal is pinned by the
	// replay's checkpoint comparison, not by the declared checkpoint.
	descendant := receipt.EventID != spec.EventID(checkpoint.Ref)
	if !descendant && computedSeal != checkpoint.StateHash {
		return fmt.Errorf("state: checkpoint.StateHash=%q does not match computed seal %q", checkpoint.StateHash, computedSeal)
	}

	// All checks passed. Commit the facts and mark the genesis writer.
	for address, held := range tempFacts {
		s.facts[address] = held
	}
	s.genesisWriter = receipt.EventID

	return nil
}

// GenesisWriter names the position-one deed every genesis fact answers to. It
// is empty in a store that was never consecrated.
func (s *State) GenesisWriter() spec.EventID {
	s.seal.RLock()
	defer s.seal.RUnlock()

	return s.genesisWriter
}

// Behold answers one fact, as an echo, together with the event that wrote it.
//
// The name is the legacy firmament's, deliberately: a reader who has learned
// to distrust that Behold should read this one and see the difference in its
// signature. The legacy call answers with a pointer; this one answers with a
// copy and a cause, and cannot be written through.
func (s *State) Behold(address Address) (Fact, error) {
	s.seal.RLock()
	defer s.seal.RUnlock()

	held, err := s.factAtLocked(address)
	if err != nil {
		return Fact{}, err
	}

	echoed, err := echoOfValue(held.Value)
	if err != nil {
		return Fact{}, fmt.Errorf("state: beholding %s: %w", address.Path(), err)
	}

	return Fact{Value: echoed, Writer: held.Writer, Moment: held.Moment}, nil
}

// WriterAt reads the event that most recently wrote address. A provenance
// check can use it without echoing the fact's value.
func (s *State) WriterAt(address Address) (spec.EventID, error) {
	s.seal.RLock()
	defer s.seal.RUnlock()

	held, err := s.factAtLocked(address)
	return held.Writer, err
}

// factAtLocked is called while holding s.seal.
func (s *State) factAtLocked(address Address) (Fact, error) {
	held, written := s.facts[address]
	if !written {
		return Fact{}, fmt.Errorf("%w: %s", ErrNoSuchFact, address.Path())
	}
	return held, nil
}

// Inscribe is the retired raw-write surface. It always refuses: an EventID is a
// name, not proof that CHRONOS carved the event. Authoritative callers use
// Kernel, which obtains and verifies an InscriptionReceipt before State changes.
func (s *State) Inscribe(address Address, value any, writer spec.EventID, moment spec.WorldMoment) error {
	if writer == "" {
		return fmt.Errorf("%w: %s", ErrUnwitnessedWrite, address.Path())
	}
	if err := s.mustBeDeclared(address); err != nil {
		return err
	}
	return fmt.Errorf("%w: raw writer %s at %s has no stone receipt",
		ErrUnwitnessedWrite, writer, address.Path())
}

// ApplyReceipt atomically applies every write proven by one carved deed. A
// State mounted in a Kernel reaches this method only after CHRONOS has verified
// the receipt against its own stone.
func (s *State) ApplyReceipt(receipt spec.InscriptionReceipt, writes map[string]any) error {
	s.seal.Lock()
	defer s.seal.Unlock()

	if s.genesisWriter == "" {
		return fmt.Errorf("%w: the state is not consecrated", ErrInvalidReceipt)
	}
	if receipt.LedgerPosition <= 1 {
		return fmt.Errorf("%w: ordinary write claims genesis position %d",
			ErrInvalidReceipt, receipt.LedgerPosition)
	}
	if s.receipts == nil {
		return fmt.Errorf("%w: no stone is mounted behind this state", ErrInvalidReceipt)
	}
	if err := s.receipts.VerifyReceipt(receipt); err != nil {
		return fmt.Errorf("%w: stone refused receipt: %v", ErrInvalidReceipt, err)
	}
	return s.applyReceipt(receipt, writes)
}

// ValidateWrites applies every state/schema/ownership guard without mutating
// the store. Kernel uses this before carving a deed so a caller error cannot
// create a verse whose promised state transition can never be applied.
func (s *State) ValidateWrites(writer spec.EventID, moment spec.WorldMoment, writes map[string]any) error {
	return s.ValidateWritesConsidering(writer, moment, writes, nil)
}

// ValidateWritesConsidering is ValidateWrites with one uncarved admission
// body's addresses visible for the check. The live catalog does not change.
func (s *State) ValidateWritesConsidering(
	writer spec.EventID,
	moment spec.WorldMoment,
	writes map[string]any,
	admission *ProspectiveAdmission,
) error {
	s.seal.RLock()
	defer s.seal.RUnlock()

	extra := extraBodies(admission)
	seen := make(map[Address]struct{}, len(writes))
	for _, path := range orderedValuePaths(writes) {
		value := writes[path]
		address, err := ParseAddress(path)
		if err != nil {
			return err
		}
		if _, duplicate := seen[address]; duplicate {
			return fmt.Errorf("state: write set repeats canonical address %s", address.Path())
		}
		seen[address] = struct{}{}
		if _, err := s.prepareFactConsidering(address, value, writer, moment, extra); err != nil {
			return err
		}
	}
	return nil
}

// ValidateValue applies the declaration and ownership guards to one prospective
// value without changing authoritative state.
func (s *State) ValidateValue(path string, value any) error {
	s.seal.RLock()
	defer s.seal.RUnlock()

	address, err := ParseAddress(path)
	if err != nil {
		return err
	}
	_, err = s.prepareFact(address, value, "prospective-writer", 0)
	return err
}

// PreviewCheckpoint renders the exact state that would stand after one owned
// write set. It does not reserve, carve, or apply the transition; the kernel
// uses it to seal a checkpoint before history is carved.
func (s *State) PreviewCheckpoint(
	writer spec.EventID,
	moment spec.WorldMoment,
	writes map[string]any,
) ([]byte, spec.Hash, error) {
	return s.PreviewCheckpointConsidering(writer, moment, writes, nil)
}

// PreviewCheckpointConsidering is PreviewCheckpoint with one uncarved
// admission body visible for write-set validation. The live catalog does
// not change.
func (s *State) PreviewCheckpointConsidering(
	writer spec.EventID,
	moment spec.WorldMoment,
	writes map[string]any,
	admission *ProspectiveAdmission,
) ([]byte, spec.Hash, error) {
	s.seal.RLock()
	defer s.seal.RUnlock()

	if s.genesisWriter == "" {
		return nil, "", fmt.Errorf("state: cannot preview before genesis")
	}
	extra := extraBodies(admission)
	prospective := make(map[Address]Fact, len(writes))
	for _, path := range orderedValuePaths(writes) {
		value := writes[path]
		address, err := ParseAddress(path)
		if err != nil {
			return nil, "", err
		}
		held, err := s.prepareFactConsidering(address, value, writer, moment, extra)
		if err != nil {
			return nil, "", err
		}
		prospective[address] = held
	}
	// The stored trees are owned and proved renderable by prepareFact.
	// Keep the read guard through rendering and borrow them internally.
	// The encoder returns bytes, never an alias to either input tree.
	return checkpointOfFacts(s.facts, prospective)
}

// PreviewGenesis renders only the exact summoned genesis facts into an empty
// store. It cannot seed State and grants no receipt authority.
func (s *State) PreviewGenesis(
	writer spec.EventID,
	moment spec.WorldMoment,
	facts map[string]any,
) ([]byte, spec.Hash, error) {
	s.seal.RLock()
	defer s.seal.RUnlock()

	if s.genesisWriter != "" || len(s.facts) != 0 {
		return nil, "", errors.New("state: genesis preview requires an empty store")
	}
	if err := exactFactValues(facts, s.initialFacts); err != nil {
		return nil, "", fmt.Errorf("state: genesis preview facts differ from summoned genesis: %w", err)
	}
	prospective := make(map[Address]Fact, len(facts))
	for _, path := range orderedValuePaths(facts) {
		value := facts[path]
		address, err := ParseAddress(path)
		if err != nil {
			return nil, "", err
		}
		if _, duplicate := prospective[address]; duplicate {
			return nil, "", fmt.Errorf("state: genesis preview repeats canonical address %s", address.Path())
		}
		held, err := s.prepareFact(address, value, writer, moment)
		if err != nil {
			return nil, "", err
		}
		prospective[address] = held
	}
	return checkpointOfFacts(prospective, nil)
}

// applyReceipt is the receipt-bearing write body with the state guard held.
// Package tests use it to exercise State ownership in isolation; authoritative
// callers use ApplyReceipt through Kernel.
func (s *State) applyReceipt(receipt spec.InscriptionReceipt, writes map[string]any) error {
	if err := receipt.Sanctify(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidReceipt, err)
	}
	if receipt.ContentHash != s.contentHash {
		return fmt.Errorf("%w: receipt names scripture %s where the state bears %s",
			ErrInvalidReceipt, receipt.ContentHash, s.contentHash)
	}
	if err := receiptCoversWrites(receipt, writes); err != nil {
		return err
	}

	prepared := make(map[Address]Fact, len(writes))
	for _, path := range orderedValuePaths(writes) {
		value := writes[path]
		address, err := ParseAddress(path)
		if err != nil {
			return err
		}
		if _, duplicate := prepared[address]; duplicate {
			return fmt.Errorf("%w: duplicate canonical address %s", ErrInvalidReceipt, address.Path())
		}
		held, err := s.prepareFact(address, value, receipt.EventID, receipt.WorldTime)
		if err != nil {
			return err
		}
		prepared[address] = held
	}
	for address, held := range prepared {
		s.facts[address] = held
	}
	return nil
}

func receiptCoversWrites(receipt spec.InscriptionReceipt, writes map[string]any) error {
	paths := make([]string, 0, len(writes))
	for path := range writes {
		canonical, err := spec.CanonicalAddress(path)
		if err != nil || canonical != path {
			return fmt.Errorf("%w: write address %q is not canonical", ErrInvalidReceipt, path)
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if len(paths) != len(receipt.Wrote) {
		return fmt.Errorf("%w: receipt names %d writes where %d were offered",
			ErrInvalidReceipt, len(receipt.Wrote), len(paths))
	}
	for index := range paths {
		if paths[index] != receipt.Wrote[index] {
			return fmt.Errorf("%w: receipt write set does not equal the offered writes",
				ErrInvalidReceipt)
		}
	}
	return nil
}

func exactFactValues(offered, declared map[string]any) error {
	if len(offered) != len(declared) {
		return fmt.Errorf("offered %d facts where %d are declared", len(offered), len(declared))
	}
	for path, expected := range declared {
		value, found := offered[path]
		if !found {
			return fmt.Errorf("missing declared fact %s", path)
		}
		left, err := spec.CanonicalBytes(value)
		if err != nil {
			return err
		}
		right, err := spec.CanonicalBytes(expected)
		if err != nil {
			return err
		}
		if string(left) != string(right) {
			return fmt.Errorf("fact %s differs from its declaration", path)
		}
	}
	return nil
}

// prepareFact applies the store's threshold without mutating its state.
func (s *State) prepareFact(address Address, value any, writer spec.EventID, moment spec.WorldMoment) (Fact, error) {
	return s.prepareFactConsidering(address, value, writer, moment, nil)
}

func (s *State) prepareFactConsidering(
	address Address,
	value any,
	writer spec.EventID,
	moment spec.WorldMoment,
	extra map[spec.EntityID]spec.ArchetypeID,
) (Fact, error) {
	if writer == "" {
		return Fact{}, fmt.Errorf("%w: %s", ErrUnwitnessedWrite, address.Path())
	}
	component, declared := s.componentForConsidering(address, extra)
	if !declared {
		return Fact{}, fmt.Errorf("%w: %s: the store bears no component form",
			ErrUndeclaredFact, address.Path())
	}
	owned, err := component.OwnAndSanctifyValueIn(value, s.catalog.Rulebook(), s.catalog.Values())
	if err != nil {
		return Fact{}, fmt.Errorf("%w: %s: %w", ErrInvalidFact, address.Path(), err)
	}
	return Fact{Value: owned, Writer: writer, Moment: moment}, nil
}

// Addresses lists every written address in canonical order. The order is by
// the address's rendered text, never by map iteration, so that a rendering of
// the store is the same rendering in every runtime.
func (s *State) Addresses() []Address {
	s.seal.RLock()
	defer s.seal.RUnlock()

	return s.addresses()
}

// addresses lists the written addresses with the guard already held.
//
// Go's read guard is not reentrant: a reader that takes it twice can be wedged
// forever by a writer arriving between the two, since the writer queues ahead of
// the second read. Checkpoint holds the guard and needs this list, so the list
// must be available without taking the guard again. This is that seam, and it is
// the reason the exported method is a wrapper rather than the work itself.
func (s *State) addresses() []Address {

	listed := make([]Address, 0, len(s.facts))
	for address := range s.facts {
		listed = append(listed, address)
	}
	sort.Slice(listed, func(i, j int) bool {
		return listed[i].Path() < listed[j].Path()
	})
	return listed
}

// Census counts the written facts.
func (s *State) Census() int {
	s.seal.RLock()
	defer s.seal.RUnlock()

	return len(s.facts)
}

// componentFor answers the component declaration governing one address. The
// catalog speaks first; an admission-created body speaks through its
// archetype's required components against the aion's own ontology forms.
func (s *State) componentFor(address Address) (spec.ComponentDeclaration, bool) {
	return s.componentForConsidering(address, nil)
}

func (s *State) componentForConsidering(
	address Address,
	extra map[spec.EntityID]spec.ArchetypeID,
) (spec.ComponentDeclaration, bool) {
	if component, declared := s.catalog.Component(address.Path()); declared {
		return component, true
	}
	entity := spec.EntityID(spec.AddressRoot(address.Path()))
	archetype, admitted := s.admittedBodies[entity]
	if !admitted && extra != nil {
		archetype, admitted = extra[entity]
	}
	if !admitted {
		return spec.ComponentDeclaration{}, false
	}
	declaration, present := s.archetypes[archetype]
	if !present {
		return spec.ComponentDeclaration{}, false
	}
	for _, required := range declaration.Required {
		if address.Path() == "entities."+string(entity)+"."+string(required) {
			component, declared := s.ontology[required]
			return component, declared
		}
	}
	return spec.ComponentDeclaration{}, false
}

// Declares answers whether one address stands on any declaration surface:
// the aion's catalog, or an admission-created body's archetype.
func (s *State) Declares(path string) bool {
	return s.DeclaresConsidering(path, nil)
}

// DeclaresConsidering is Declares with one uncarved admission body visible.
func (s *State) DeclaresConsidering(path string, admission *ProspectiveAdmission) bool {
	s.seal.RLock()
	defer s.seal.RUnlock()
	address, err := ParseAddress(path)
	if err != nil {
		return false
	}
	_, declared := s.componentForConsidering(address, extraBodies(admission))
	return declared
}

// mustBeDeclared refuses an address the aion never declared. The store is
// bounded by the summoning: a runtime that could invent addresses could write
// facts no law reads and no checkpoint expects.
func (s *State) mustBeDeclared(address Address) error {
	// A store with no declaration surface is refused outright rather than left
	// unbounded. Failing open here would be the worst of the available
	// failures: writes would be admitted at addresses no law reads, and the
	// checkpoint would seal them, so a replay would compare two stores that
	// agree about facts the aion never declared.
	if _, declared := s.componentFor(address); !declared {
		return fmt.Errorf("%w: %s", ErrUndeclaredFact, address.Path())
	}
	return nil
}

// ---------------------------------------------------------------------------
// The checkpoint
// ---------------------------------------------------------------------------

// Checkpoint renders the whole authoritative store as the exact bytes its seal
// is taken over, together with that seal.
//
// The rendering is total and ordered: every written address in canonical text
// order, each with its value, its writer, and the moment it was written. The
// writer belongs in the bytes because two runtimes that hold the same values
// for different reasons have not agreed about the world — they have agreed
// about a coincidence, and a replay that accepted it would be proving nothing.
func (s *State) Checkpoint() (bytes []byte, seal spec.Hash, err error) {
	s.seal.RLock()
	defer s.seal.RUnlock()
	return checkpointOfFacts(s.facts, nil)
}

func checkpointOfFacts(facts, writes map[Address]Fact) ([]byte, spec.Hash, error) {
	rendered := make(map[string]any, len(facts)+len(writes))
	for address, held := range facts {
		if _, replaced := writes[address]; !replaced {
			rendered[address.Path()] = checkpointEntry(held)
		}
	}
	for address, held := range writes {
		rendered[address.Path()] = checkpointEntry(held)
	}

	// The map's iteration order cannot reach the bytes: the canonical encoder
	// ascends its keys. That is the same encoder the aion's own seal is taken
	// with, and there is deliberately no second one.
	canonical, err := spec.CanonicalOwnedBytes(rendered)
	if err != nil {
		return nil, "", fmt.Errorf("state: rendering the checkpoint: %w", err)
	}
	return canonical, spec.DigestOf(canonical), nil
}

func checkpointEntry(held Fact) map[string]any {
	return map[string]any{
		"value":  held.Value,
		"writer": string(held.Writer),
		"moment": uint64(held.Moment),
	}
}

// Seal is the checkpoint's digest alone, for a caller who wants to compare
// worlds without holding both renderings.
func (s *State) Seal() (spec.Hash, error) {
	// Checkpoint takes the read guard itself; this holds none, so there is no
	// nesting to reason about.
	_, seal, err := s.Checkpoint()
	return seal, err
}

// EmptyStateSeal is the seal of the factual state that stood before the
// first light: no facts, no writers, no moments. The genesis deed names it
// as the state it found, so even the first hop of the history verifies
// against a declared prior state.
var EmptyStateSeal = func() spec.Hash {
	seal, err := spec.CanonicalDigest(map[string]any{})
	if err != nil {
		panic("genesis: the unborn world refuses its own seal: " + err.Error())
	}
	return seal
}()

// ---------------------------------------------------------------------------
// The threshold
// ---------------------------------------------------------------------------
//
// Both directions across the store's boundary pass through the canonical form.
// This is stricter than a deep copy and cheaper to trust: a value that cannot
// be rendered canonically cannot be stored at all, so the store can never come
// to hold something a checkpoint would later refuse to seal. It also means
// there is exactly one definition of "a copy" here, rather than one per type.

// echoOfValue renders a stored value as a reader may hold it, harmlessly. The
// echo shares no memory with the authority, so writing through it changes
// nothing that is true.
func echoOfValue(value any) (any, error) {
	return spec.CanonicalValue(value)
}
