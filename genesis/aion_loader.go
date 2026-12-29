package genesis

// This file is the summoning. It is the strict gate through which a declared
// aion becomes a thing this runtime will speak about.
//
// The legacy awakening in loader.go reads a world that a trusted author laid
// out on disk. The summoning reads an aion that arrives as one resolved
// scripture and assumes nothing about its author. Where the awakening is
// permissive, the summoning is closed: an aion enters only if its protocol
// version is the one this build implements, its seal matches its content, its
// every reference lands on something declared, and every consumer of every
// field is named. Anything less is refused, and the refusal says why.
//
// Nothing here reaches into the legacy kernel and nothing here changes it. A
// summoned aion and an awakened world are different things that happen to live
// in one package.

import (
	"errors"
	"fmt"
	"os"
	"sort"

	"github.com/origin-realm/origin/proto/spec"
)

// SummonedRealm is one aion admitted into this runtime, together with the
// indices that prove its declarations reach each other.
//
// It retains admitted declarations and trusted value-reader callables, but
// holds no world mutation authority. Later phases mount authority, subjects,
// and materialization on top of it.
type SummonedRealm struct {
	realm     spec.Realm
	scripture []byte
	seal      spec.Hash
	catalog   spec.SemanticFieldCatalog
	registry  ImplementationRegistry
	initial   map[string]any

	// One immutable context governs every later ingress and recovery.
	values spec.ValueContext

	// lawOrder is a deterministic topological order over declared laws.
	// A law never appears before a law it depends on.
	lawOrder []spec.LawID

	// containment maps each location to its declared parent, if any.
	containment map[spec.LocationID]spec.LocationID

	// crossings lists the verb-governed edges out of each location.
	crossings map[spec.LocationID][]spec.TopologyEdge

	// verbLaw names the law that governs each declared verb.
	verbLaw map[spec.VerbID]spec.LawID
}

// ImplementationRegistry binds each declared law to the implementation that
// must exist for the law to be more than prose.
//
// An aion may name an implementation this build does not carry. That is not a
// malformed aion; it is an aion this runtime cannot honour. The distinction is
// kept, because conflating them would let a runtime claim conformance it does
// not have.
type ImplementationRegistry struct {
	byLaw    map[spec.LawID]string
	bindings HostRegistry
}

// Implementation reports the implementation bound to one law.
func (r ImplementationRegistry) Implementation(law spec.LawID) (string, bool) {
	name, bound := r.byLaw[law]
	return name, bound
}

// Laws lists every registered law in deterministic order.
func (r ImplementationRegistry) Laws() []spec.LawID {
	laws := make([]spec.LawID, 0, len(r.byLaw))
	for law := range r.byLaw {
		laws = append(laws, law)
	}
	sort.Slice(laws, func(i, j int) bool { return laws[i] < laws[j] })
	return laws
}

// Implementations lists every distinct implementation the aion requires, in
// deterministic order. A host uses this to answer whether it can honour the
// aion before admitting anyone into it.
func (r ImplementationRegistry) Implementations() []string {
	seen := make(map[string]struct{}, len(r.byLaw))
	names := make([]string, 0, len(r.byLaw))
	for _, name := range r.byLaw {
		if _, known := seen[name]; known {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Binding answers the complete host contract behind one executable name.
func (r ImplementationRegistry) Binding(kind HostKind, implementation string) (HostBinding, bool) {
	return r.bindings.Binding(kind, implementation)
}

// Bindings renders every host contract selected by the realm.
func (r ImplementationRegistry) Bindings() []HostBinding { return r.bindings.Bindings() }

func (r ImplementationRegistry) clone() ImplementationRegistry {
	owned := ImplementationRegistry{
		byLaw:    make(map[spec.LawID]string, len(r.byLaw)),
		bindings: r.bindings.clone(),
	}
	for law, implementation := range r.byLaw {
		owned.byLaw[law] = implementation
	}
	return owned
}

// Realm returns an owned copy of the admitted declarations.
func (s *SummonedRealm) Realm() spec.Realm { return cloneRealm(s.realm) }

// Scripture returns an owned copy of the canonical bytes that were sealed.
func (s *SummonedRealm) Scripture() []byte {
	return append([]byte(nil), s.scripture...)
}

// ContentHash is the admitted realm's verified scripture seal.
func (s *SummonedRealm) ContentHash() spec.Hash { return s.seal }

// GenesisCheckpoint returns the exact checkpoint admitted at summoning.
func (s *SummonedRealm) GenesisCheckpoint() spec.GenesisCheckpoint {
	return s.realm.Genesis.Checkpoint
}

// Catalog returns an owned semantic-field catalog.
func (s *SummonedRealm) Catalog() spec.SemanticFieldCatalog { return s.catalog.Clone() }

// Registry returns an owned implementation registry.
func (s *SummonedRealm) Registry() ImplementationRegistry { return s.registry.clone() }

// LawOrder returns an owned deterministic law order.
func (s *SummonedRealm) LawOrder() []spec.LawID {
	return append([]spec.LawID(nil), s.lawOrder...)
}

// Containment returns an owned location-parent index.
func (s *SummonedRealm) Containment() map[spec.LocationID]spec.LocationID {
	owned := make(map[spec.LocationID]spec.LocationID, len(s.containment))
	for location, parent := range s.containment {
		owned[location] = parent
	}
	return owned
}

// Crossings returns owned topology edges by location.
func (s *SummonedRealm) Crossings() map[spec.LocationID][]spec.TopologyEdge {
	owned := make(map[spec.LocationID][]spec.TopologyEdge, len(s.crossings))
	for location, edges := range s.crossings {
		owned[location] = append([]spec.TopologyEdge(nil), edges...)
	}
	return owned
}

// VerbLaw returns an owned verb-to-law index.
func (s *SummonedRealm) VerbLaw() map[spec.VerbID]spec.LawID {
	owned := make(map[spec.VerbID]spec.LawID, len(s.verbLaw))
	for verb, law := range s.verbLaw {
		owned[verb] = law
	}
	return owned
}

// InitialFacts returns the exact declared genesis facts as owned canonical
// values, addressed the same way State addresses them.
func (s *SummonedRealm) InitialFacts() map[string]any {
	echo, err := spec.CanonicalValue(s.initial)
	if err != nil {
		panic(fmt.Sprintf("summon: admitted initial facts became unrenderable: %v", err))
	}
	return echo.(map[string]any)
}

func initialFactsOfRealm(realm spec.Realm) (map[string]any, error) {
	facts := make(map[string]any)
	for _, entity := range realm.Genesis.InitialEntities {
		for component, raw := range entity.Components {
			value, err := spec.CanonicalValue(raw)
			if err != nil {
				return nil, fmt.Errorf("genesis fact %s.%s cannot be owned: %w",
					entity.EntityID, component, err)
			}
			facts["entities."+string(entity.EntityID)+"."+string(component)] = value
		}
	}
	return facts, nil
}

// SummonRealm admits one aion from its resolved scripture.
//
// The rite is ordered so that each refusal names the earliest thing that is
// wrong: shape, then version, then coherence, then seal, then reach. An aion
// that survives all five is one this runtime may speak about without
// qualification.
func SummonRealm(scripture []byte, offered ...HostRegistry) (*SummonedRealm, error) {
	return summonRealm(scripture, nil, offered...)
}

// SummonRealmWithValues binds exact callable value contracts before admitting
// the package. The same context remains attached through execution and replay.
func SummonRealmWithValues(scripture []byte, host HostRegistry, readers ...HostValueReader) (*SummonedRealm, error) {
	return summonRealm(scripture, readers, host)
}

func summonRealm(scripture []byte, readers []HostValueReader, offered ...HostRegistry) (*SummonedRealm, error) {
	if len(scripture) == 0 {
		return nil, errors.New("summon: no scripture was offered")
	}
	if len(offered) != 1 || len(offered[0].bindings) == 0 {
		return nil, errors.New("summon: the host offers no implementation registry")
	}

	// The set is the floor this build carries plus the books the host offers.
	// This is the one site that supplies that set; every later gate receives
	// the same members and does not read the compiled list of its own.
	values, err := bindValueContext(scripture, offered[0], readers)
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}
	installed := values.Installed()

	// Shape. DecodeRealm refuses unknown fields, duplicate keys, and trailing
	// content, so an aion cannot smuggle meaning past the type system.
	realm, err := spec.DecodeRealmIn(scripture, values)
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	// Version. The declared protocol version binds the loader exactly: an aion
	// written against a different protocol is refused rather than
	// approximated, because a near-miss interpreter is the one thing a
	// deterministic world cannot survive.
	if err := bindProtocolVersion(realm.Identity.ProtocolVersion); err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	// Rulebook. The declared rulebook binds the loader exactly: an aion written
	// against a rulebook the supplied set does not hold is refused rather than
	// trusted. Omission means the installed Realm version set. The same set
	// is counted here as at decode, so the loader and the identity rite cannot
	// disagree about its members.
	if err := bindRulebook(realm.Identity.Rulebook, installed); err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	// Coherence. All twelve declarations, and every cross-class reference the
	// covenant already knows how to check.
	if err := realm.SanctifyIn(values); err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	// Seal. The aion's claimed identity must be the identity its own content
	// produces.
	if err := spec.VerifyContentHash(*realm); err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}
	canonical, err := spec.CanonicalScripture(*realm)
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	// Reach. Every reference lands, and every field names its consumers.
	catalog, err := spec.BindReferencesIn(*realm, values)
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	registry, err := bindImplementations(*realm, offered[0])
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}
	if err := bindRulebookContract(*realm, offered[0]); err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}
	order, err := orderLaws(*realm)
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}
	initial, err := initialFactsOfRealm(*realm)
	if err != nil {
		return nil, fmt.Errorf("summon: %w", err)
	}

	return &SummonedRealm{
		realm:       cloneRealm(*realm),
		scripture:   append([]byte(nil), canonical...),
		seal:        realm.Identity.ContentHash,
		catalog:     catalog.Clone(),
		registry:    registry.clone(),
		initial:     initial,
		values:      values,
		lawOrder:    append([]spec.LawID(nil), order...),
		containment: indexContainment(*realm),
		crossings:   indexCrossings(*realm),
		verbLaw:     indexVerbLaw(*realm),
	}, nil
}

// SummonRealmFile reads one aion from disk and summons it.
func SummonRealmFile(path string, host ...HostRegistry) (*SummonedRealm, error) {
	scripture, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("summon %s: %w", path, err)
	}
	summoned, err := SummonRealm(scripture, host...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return summoned, nil
}

// bindProtocolVersion refuses any version outside the closed set this build
// implements. The set itself lives in one place — the covenant package — so
// the loader and the identity rite can never disagree about its members.
func bindProtocolVersion(declared string) error {
	if declared == "" {
		return errors.New("aion declares no protocol version")
	}
	if err := spec.SanctifyProtocolVersion(declared); err != nil {
		return fmt.Errorf("aion declares an unsupported protocol and will not be approximated: %w", err)
	}
	return nil
}

// bindRulebook refuses any rulebook outside the closed set the caller supplies.
// A blank declaration binds the installed Realm version set and does not
// consult the members.
func bindRulebook(declared string, installed []string) error {
	if err := spec.SanctifyRulebook(declared, installed); err != nil {
		return fmt.Errorf("aion declares a rulebook this runtime does not hold and will not be trusted: %w", err)
	}
	return nil
}

// offeredRulebooks is the one site that names the floor this build carries
// and joins it to the books the host offered. No other site answers
// membership from the compiled list.
func offeredRulebooks(host HostRegistry) []string {
	installed := append([]string(nil), spec.InstalledRulebooks()...)
	seen := make(map[string]struct{}, len(installed)+len(host.books))
	for _, name := range installed {
		seen[name] = struct{}{}
	}
	extra := make([]string, 0, len(host.books))
	for name := range host.books {
		if _, exists := seen[name]; exists {
			continue
		}
		extra = append(extra, name)
	}
	sort.Strings(extra)
	return append(installed, extra...)
}

// bindRulebookContract matches a declared book contract against the host
// offering. Omission means there is no contract and nothing is matched.
// The match sits after the seal and before the world is handed back, the
// same window a law's surface is matched in.
func bindRulebookContract(realm spec.Realm, host HostRegistry) error {
	declared := realm.Identity.RulebookBinding
	if declared == nil {
		return nil
	}
	name := realm.Identity.Rulebook
	offered, present := host.Book(name)
	if !present {
		return fmt.Errorf("rulebook %q is not offered by the host", name)
	}
	expected, err := normalizeHostBook(HostBook{
		Name: name, Version: declared.Version, Surface: declared.Surface, Values: declared.Values,
	}, false)
	if err != nil {
		return fmt.Errorf("rulebook %q: %w", name, err)
	}
	if offered.Version != expected.Version {
		return fmt.Errorf("rulebook %q version %q does not match host version %q",
			name, declared.Version, offered.Version)
	}
	if !sameStrings(offered.Surface, expected.Surface) {
		return fmt.Errorf("rulebook %q surface does not match the host book", name)
	}
	if offered.Digest != expected.Digest {
		return fmt.Errorf("rulebook %q does not exactly match version %q and its declared surface",
			name, declared.Version)
	}
	return nil
}

// bindImplementations builds the law-to-implementation registry and refuses a
// aion whose laws contend for one verb or name no implementation at all.
func bindImplementations(realm spec.Realm, host HostRegistry) (ImplementationRegistry, error) {
	required, err := requiredHostBindings(realm)
	if err != nil {
		return ImplementationRegistry{}, err
	}
	selected := HostRegistry{bindings: make(map[hostBindingKey]HostBinding, len(required))}
	for _, expected := range required {
		installed, present := host.Binding(expected.Kind, expected.Implementation)
		if !present {
			return ImplementationRegistry{}, fmt.Errorf("%s implementation %q is not installed by the host",
				expected.Kind, expected.Implementation)
		}
		if installed.Version != expected.Version || installed.Digest != expected.Digest ||
			!sameStrings(installed.Reads, expected.Reads) || !sameStrings(installed.Writes, expected.Writes) {
			return ImplementationRegistry{}, fmt.Errorf(
				"%s implementation %q does not exactly match version %q and its declared surface",
				expected.Kind, expected.Implementation, expected.Version)
		}
		key := hostBindingKey{kind: expected.Kind, implementation: expected.Implementation}
		selected.bindings[key] = cloneHostBinding(installed)
	}

	registry := ImplementationRegistry{
		byLaw:    make(map[spec.LawID]string, len(realm.Laws.Laws)),
		bindings: selected,
	}

	for _, law := range realm.Laws.Laws {
		if law.Implementation == "" {
			return ImplementationRegistry{}, fmt.Errorf("law %q names no implementation", law.LawID)
		}
		if _, twice := registry.byLaw[law.LawID]; twice {
			return ImplementationRegistry{}, fmt.Errorf("law %q is declared more than once", law.LawID)
		}
		registry.byLaw[law.LawID] = law.Implementation
	}

	// Every verb must be governed by a law this aion declares, or an attempt
	// would reach no authority and the refusal would have no author.
	for _, verb := range realm.Verbs.Verbs {
		if _, governed := registry.byLaw[verb.GoverningLaw]; !governed {
			return ImplementationRegistry{}, fmt.Errorf(
				"verb %q is governed by law %q, which this aion does not declare",
				verb.VerbID, verb.GoverningLaw)
		}
	}
	return registry, nil
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// orderLaws returns a deterministic topological order over declared laws.
//
// Phase 0 already refuses dependency cycles. This produces the order a later
// phase evaluates in, and it is deterministic by construction: ties break on
// law id, never on map iteration.
func orderLaws(realm spec.Realm) ([]spec.LawID, error) {
	dependencies := make(map[spec.LawID][]spec.LawID, len(realm.Laws.Laws))
	declared := make(map[spec.LawID]struct{}, len(realm.Laws.Laws))
	for _, law := range realm.Laws.Laws {
		declared[law.LawID] = struct{}{}
		dependencies[law.LawID] = law.DependsOn
	}

	identifiers := make([]spec.LawID, 0, len(declared))
	for law := range declared {
		identifiers = append(identifiers, law)
	}
	sort.Slice(identifiers, func(i, j int) bool { return identifiers[i] < identifiers[j] })

	const (
		unvisited = 0
		visiting  = 1
		settled   = 2
	)
	state := make(map[spec.LawID]int, len(declared))
	order := make([]spec.LawID, 0, len(declared))

	var walk func(spec.LawID) error
	walk = func(law spec.LawID) error {
		switch state[law] {
		case visiting:
			return fmt.Errorf("law dependency cycle reaches %q", law)
		case settled:
			return nil
		}
		state[law] = visiting

		ordered := append([]spec.LawID(nil), dependencies[law]...)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
		for _, dependency := range ordered {
			if _, exists := declared[dependency]; !exists {
				return fmt.Errorf("law %q depends on undeclared law %q", law, dependency)
			}
			if err := walk(dependency); err != nil {
				return err
			}
		}
		state[law] = settled
		order = append(order, law)
		return nil
	}

	for _, law := range identifiers {
		if err := walk(law); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// indexContainment records the declared parent of each location.
func indexContainment(realm spec.Realm) map[spec.LocationID]spec.LocationID {
	containment := make(map[spec.LocationID]spec.LocationID)
	for _, location := range realm.Space.Locations {
		if location.Parent != nil {
			containment[location.LocationID] = *location.Parent
		}
	}
	return containment
}

// indexCrossings groups declared edges by their origin, in declared order.
func indexCrossings(realm spec.Realm) map[spec.LocationID][]spec.TopologyEdge {
	crossings := make(map[spec.LocationID][]spec.TopologyEdge)
	for _, edge := range realm.Space.Edges {
		crossings[edge.From] = append(crossings[edge.From], edge)
	}
	return crossings
}

// indexVerbLaw names the governing law of each declared verb.
func indexVerbLaw(realm spec.Realm) map[spec.VerbID]spec.LawID {
	governance := make(map[spec.VerbID]spec.LawID, len(realm.Verbs.Verbs))
	for _, verb := range realm.Verbs.Verbs {
		governance[verb.VerbID] = verb.GoverningLaw
	}
	return governance
}

// Values returns the immutable context selected at this summoning.
func (s *SummonedRealm) Values() spec.ValueContext { return s.values }

// SummonRealmFileWithValues reads one package and uses the executable value gate.
func SummonRealmFileWithValues(path string, host HostRegistry, readers ...HostValueReader) (*SummonedRealm, error) {
	scripture, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("summon %s: %w", path, err)
	}
	summoned, err := SummonRealmWithValues(scripture, host, readers...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return summoned, nil
}
