package spec

// This file answers one question for every semantic field an aion declares:
// who consumes it?
//
// A declaration that parses but reaches no consumer is inert data wearing the
// costume of law. Shape validation checks each declaration in isolation.
// Reference binding connects the declarations: law reads, effect writes,
// and gaze sources must all resolve to something the aion declared. An
// unresolved reference is an error, not a warning.

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// SubjectRole is the path root standing for the acting incarnation's own body.
// It is not a genesis entity: it is whoever is bound at the moment the law runs.
const SubjectRole = "subject"

// IntentRole is the path root for values carried by the submitted intent.
const IntentRole = "intent"

// WorldRole is the pseudo-surface carrying protocol-owned world values.
const WorldRole = "world"

// entitiesRoot prefixes the address of any declared entity's component.
const entitiesRoot = "entities"

// These reserved addresses read the acting subject's identity without
// declaring ontology components.
const (
	SubjectSelfIDPath        = "subject.self-id"
	SubjectIncarnationIDPath = "subject.incarnation-id"
)

// errNotAnAddress refuses text that does not name a state or pseudo address.
var errNotAnAddress = errors.New(
	"not an address; expected entities.<entity_id>.<component_id>, " +
		"subject.<component_id>, intent.<argument>, or world.time")

// FieldConsumer names one place a semantic field is consumed.
type FieldConsumer struct {
	Kind  string // "law-read", "law-write", "effect", "invariant", "precondition", "gaze"
	Owner string // the law, profile, or clause that consumes it
}

// SemanticField is one addressable piece of declared world state together with
// every consumer that reaches it.
type SemanticField struct {
	Root      string      // entity id, or SubjectRole
	Component ComponentID // the declared component addressed
	Consumers []FieldConsumer
}

// Path returns the canonical field address: subject.<component_id> for the
// acting subject or entities.<entity_id>.<component_id> for an entity.
func (f SemanticField) Path() string {
	if f.Root == SubjectRole {
		return f.Root + "." + string(f.Component)
	}
	return entitiesRoot + "." + f.Root + "." + string(f.Component)
}

// SemanticFieldCatalog is the aion's complete field inventory: every declared
// address, and every consumer bound to it. A catalog is only built for a realm
// whose references all resolve, so its existence is itself the proof.
type SemanticFieldCatalog struct {
	fields          map[string]*SemanticField
	roots           map[string]ArchetypeID
	regions         map[string]RegionID
	implementations []string
	components      map[ComponentID]ComponentDeclaration
	verbs           map[VerbID]VerbDeclaration
	streams         map[StreamID]struct{}
	profiles        map[ProfileID]struct{}
	residentIDs     bool
	rulebook        string

	// values is the one bound context this catalog was built in. It travels
	// with every copy, because the store, the materializer and the observer
	// reach their value gates through this catalog and must not answer a kind
	// question from a second reading.
	values ValueContext
}

// Clone returns an owned catalog with no mutable storage shared with its source.
func (c SemanticFieldCatalog) Clone() SemanticFieldCatalog {
	owned := SemanticFieldCatalog{
		fields:          make(map[string]*SemanticField, len(c.fields)),
		roots:           make(map[string]ArchetypeID, len(c.roots)),
		regions:         make(map[string]RegionID, len(c.regions)),
		implementations: append([]string(nil), c.implementations...),
		components:      make(map[ComponentID]ComponentDeclaration, len(c.components)),
		verbs:           make(map[VerbID]VerbDeclaration, len(c.verbs)),
		streams:         make(map[StreamID]struct{}, len(c.streams)),
		profiles:        make(map[ProfileID]struct{}, len(c.profiles)),
		residentIDs:     c.residentIDs,
		rulebook:        c.rulebook,
		values:          c.values,
	}
	for path, field := range c.fields {
		copied := *field
		copied.Consumers = append([]FieldConsumer(nil), field.Consumers...)
		owned.fields[path] = &copied
	}
	for root, archetype := range c.roots {
		owned.roots[root] = archetype
	}
	for root, region := range c.regions {
		owned.regions[root] = region
	}
	for component, declaration := range c.components {
		owned.components[component] = cloneComponent(declaration)
	}
	for verb, declaration := range c.verbs {
		declaration.Arguments = append([]ArgumentDeclaration(nil), declaration.Arguments...)
		declaration.Origins = append([]IntentOrigin(nil), declaration.Origins...)
		owned.verbs[verb] = declaration
	}
	for stream := range c.streams {
		owned.streams[stream] = struct{}{}
	}
	for profile := range c.profiles {
		owned.profiles[profile] = struct{}{}
	}
	return owned
}

// Rulebook is the book the catalog was bound under. It is the name the
// realm already declared; the catalog does not decode it again.
func (c SemanticFieldCatalog) Rulebook() string { return c.rulebook }

// Component returns the declaration governing one catalogued state address.
func (c SemanticFieldCatalog) Component(path string) (ComponentDeclaration, bool) {
	field, declared := c.fields[path]
	if !declared {
		return ComponentDeclaration{}, false
	}
	component, declared := c.components[field.Component]
	if !declared {
		return ComponentDeclaration{}, false
	}
	return cloneComponent(component), true
}

func cloneComponent(component ComponentDeclaration) ComponentDeclaration {
	owned := component
	owned.Enum = append([]string(nil), component.Enum...)
	owned.Default = append(json.RawMessage(nil), component.Default...)
	if component.Minimum != nil {
		minimum := *component.Minimum
		owned.Minimum = &minimum
	}
	if component.Maximum != nil {
		maximum := *component.Maximum
		owned.Maximum = &maximum
	}
	return owned
}

// Fields returns every catalogued field in canonical path order.
func (c SemanticFieldCatalog) Fields() []SemanticField {
	paths := make([]string, 0, len(c.fields))
	for path := range c.fields {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	ordered := make([]SemanticField, 0, len(paths))
	for _, path := range paths {
		field := *c.fields[path]
		field.Consumers = append([]FieldConsumer(nil), field.Consumers...)
		ordered = append(ordered, field)
	}
	return ordered
}

// Declares reports whether one canonical path is a field the aion declared.
// The authoritative store asks this before admitting a write, so that a
// misspelled address becomes a refusal rather than a new place to keep truth.
func (c SemanticFieldCatalog) Declares(path string) bool {
	if path == "world.time" {
		return true
	}
	if c.residentIDs && (path == SubjectSelfIDPath || path == SubjectIncarnationIDPath) {
		return true
	}
	_, known := c.fields[path]
	return known
}

// Consumers reports who reaches one declared path. The answer is a copy: a
// caller who appends to it must not thereby rewrite what the summoning bound.
func (c SemanticFieldCatalog) Consumers(path string) []FieldConsumer {
	field, known := c.fields[path]
	if !known {
		return nil
	}
	return append([]FieldConsumer(nil), field.Consumers...)
}

// Unconsumed lists declared fields that no law, gaze, or clause reaches.
// An aion may hold such fields, but a runtime that claims to implement them
// would be lying, so the loader surfaces them rather than hiding them.
func (c SemanticFieldCatalog) Unconsumed() []string {
	idle := make([]string, 0)
	for path, field := range c.fields {
		if len(field.Consumers) == 0 {
			idle = append(idle, path)
		}
	}
	sort.Strings(idle)
	return idle
}

// BindReferences builds the field catalog and refuses any realm whose declared
// references do not land on declared content.
//
// Shape validation checks declarations; reference binding checks where they
// lead. Together they ensure that each claim has an address and every address
// resolves to a declaration.
func BindReferences(realm Realm) (*SemanticFieldCatalog, error) {
	return BindReferencesIn(realm, ValueContext{})
}

// BindReferencesIn binds declarations in the same immutable context that
// admitted their kinds and values. A readerless wrapper cannot admit an added
// meaning merely because no literal exercises it yet.
func BindReferencesIn(realm Realm, admitted ValueContext) (*SemanticFieldCatalog, error) {
	if err := realm.Identity.sanctifyDeclaredValues(); err != nil {
		return nil, err
	}
	if err := admitted.requireDeclaredReaders(realm.Identity.declaredValues(), realm.Identity.Rulebook); err != nil {
		return nil, err
	}
	if realm.Identity.declaredValues() != nil {
		for _, component := range realm.Ontology.Components {
			if err := admitted.admitKind(component.Kind, realm.Identity.Rulebook); err != nil {
				return nil, err
			}
		}
		if err := realm.Verbs.SanctifyIn(realm.Identity.Rulebook, admitted); err != nil {
			return nil, err
		}
	}
	componentForms := make(map[ComponentID]ComponentDeclaration, len(realm.Ontology.Components))
	for _, component := range realm.Ontology.Components {
		componentForms[component.ComponentID] = component
	}
	archetypeForms := make(map[ArchetypeID]ArchetypeDeclaration, len(realm.Ontology.Archetypes))
	for _, archetype := range realm.Ontology.Archetypes {
		archetypeForms[archetype.ArchetypeID] = archetype
	}

	catalog := &SemanticFieldCatalog{
		fields:      make(map[string]*SemanticField),
		roots:       make(map[string]ArchetypeID),
		regions:     make(map[string]RegionID),
		components:  make(map[ComponentID]ComponentDeclaration, len(componentForms)),
		verbs:       make(map[VerbID]VerbDeclaration, len(realm.Verbs.Verbs)),
		streams:     make(map[StreamID]struct{}, len(realm.Dynamics.EntropyStreams)),
		profiles:    make(map[ProfileID]struct{}, len(realm.Observation.Profiles)),
		residentIDs: len(realm.Genesis.Residents) != 0,
		rulebook:    realm.Identity.Rulebook,
		values:      admitted,
	}
	for component, declaration := range componentForms {
		catalog.components[component] = cloneComponent(declaration)
	}
	for _, verb := range realm.Verbs.Verbs {
		owned := verb
		owned.Arguments = append([]ArgumentDeclaration(nil), verb.Arguments...)
		owned.Origins = append([]IntentOrigin(nil), verb.Origins...)
		catalog.verbs[verb.VerbID] = owned
	}
	for _, stream := range realm.Dynamics.EntropyStreams {
		catalog.streams[stream.StreamID] = struct{}{}
	}
	for _, profile := range realm.Observation.Profiles {
		catalog.profiles[profile.ProfileID] = struct{}{}
	}
	for _, law := range realm.Laws.Laws {
		catalog.implementations = append(catalog.implementations, law.Implementation)
	}

	// Every genesis entity contributes the components its archetype requires,
	// plus any it was seeded with. These are the addresses that exist at moment
	// zero.
	for _, entity := range realm.Genesis.InitialEntities {
		root := string(entity.EntityID)
		catalog.roots[root] = entity.Archetype

		archetype, declared := archetypeForms[entity.Archetype]
		if !declared {
			return nil, fmt.Errorf("entity %q claims undeclared archetype %q", root, entity.Archetype)
		}
		for _, required := range archetype.Required {
			catalog.declare(root, required)
		}
		for component := range entity.Components {
			catalog.declare(root, component)
		}
	}

	// A latent region supplies addresses before anything occupies it. Its
	// declared demand paths are what causal demand may reach for; reading one is
	// how a region is asked to become detailed. These addresses are declared, so
	// a law may bind to them, and the tier they resolve at is the
	// materializer's business rather than the binder's.
	for _, region := range realm.Materialization.Regions {
		seenDemand := make(map[string]struct{}, len(region.DemandPaths))
		for _, demand := range region.DemandPaths {
			canonical, err := canonicalPath(demand)
			if err != nil {
				return nil, fmt.Errorf(
					"region %q declares demand path %q: %w", region.RegionID, demand, err)
			}
			segments := strings.Split(canonical, ".")
			component := ComponentID(segments[len(segments)-1])
			if _, provided := componentForms[component]; !provided {
				return nil, fmt.Errorf(
					"region %q demands undeclared component %q", region.RegionID, component)
			}
			if _, duplicate := seenDemand[canonical]; duplicate {
				return nil, fmt.Errorf("region %q declares demand path %q more than once after canonicalization",
					region.RegionID, canonical)
			}
			seenDemand[canonical] = struct{}{}

			root := rootOf(canonical)
			_, existingEntity := catalog.roots[root]
			if !existingEntity && root != string(region.RegionID) {
				return nil, fmt.Errorf(
					"region %q cannot declare unrelated root %q through demand path %q",
					region.RegionID, root, demand)
			}
			if owner, claimed := catalog.regions[root]; claimed && owner != region.RegionID {
				return nil, fmt.Errorf("regions %q and %q both claim root %q", owner, region.RegionID, root)
			}
			if !existingEntity {
				catalog.regions[root] = region.RegionID
				catalog.declare(root, component)
			} else if !catalog.Declares(canonical) {
				return nil, fmt.Errorf("region %q demands %q, which the existing root does not declare",
					region.RegionID, demand)
			}
		}
	}

	// The subject root addresses whichever incarnation is acting, whether
	// declared at genesis or admitted at the boundary. A subject component
	// is bound only when every possible standing supplies it.
	// A world that declares nobody arrives has no destination incarnation to
	// bind; residents are still proved against the entities and profiles they
	// name. A law that reads a subject address in such a world is refused:
	// there is no declared shape for a subject.
	entities := make(map[EntityID]InitialEntity, len(realm.Genesis.InitialEntities))
	for _, entity := range realm.Genesis.InitialEntities {
		entities[entity.EntityID] = entity
	}
	if realm.Boundary.DeclaresNoEntry() {
		for _, resident := range realm.Genesis.Residents {
			if _, exists := entities[resident.EntityID]; !exists {
				return nil, fmt.Errorf("declared resident %q uses unknown entity %q", resident.SelfID, resident.EntityID)
			}
			if _, exists := catalog.profiles[resident.ProfileID]; !exists {
				return nil, fmt.Errorf("declared resident %q uses unknown profile %q", resident.SelfID, resident.ProfileID)
			}
		}
	} else {
		admitted := realm.Boundary.Admission.DestinationArchetype
		archetype, declared := archetypeForms[admitted]
		if !declared {
			return nil, fmt.Errorf(
				"boundary admits into undeclared archetype %q", admitted)
		}
		catalog.roots[SubjectRole] = admitted
		common := make(map[ComponentID]struct{}, len(archetype.Required))
		for _, component := range archetype.Required {
			common[component] = struct{}{}
		}
		for _, resident := range realm.Genesis.Residents {
			entity, exists := entities[resident.EntityID]
			if !exists {
				return nil, fmt.Errorf("declared resident %q uses unknown entity %q", resident.SelfID, resident.EntityID)
			}
			if _, exists := catalog.profiles[resident.ProfileID]; !exists {
				return nil, fmt.Errorf("declared resident %q uses unknown profile %q", resident.SelfID, resident.ProfileID)
			}
			for component := range common {
				if _, supplied := entity.Components[component]; !supplied {
					delete(common, component)
				}
			}
		}
		for component := range common {
			catalog.declare(SubjectRole, component)
		}
	}

	if err := catalog.bindLaws(realm, componentForms); err != nil {
		return nil, err
	}
	if err := catalog.bindGaze(realm); err != nil {
		return nil, err
	}
	if err := catalog.bindDrivers(realm); err != nil {
		return nil, err
	}
	if err := catalog.bindLifecycle(realm); err != nil {
		return nil, err
	}
	if err := catalog.bindRefinements(realm); err != nil {
		return nil, err
	}
	return catalog, nil
}

// declare records one addressable field. Entity fields are stored under the
// normative `entities.` prefix; the subject role carries two segments.
func (c *SemanticFieldCatalog) declare(root string, component ComponentID) {
	path := root + "." + string(component)
	if root != SubjectRole {
		path = entitiesRoot + "." + path
	}
	if _, known := c.fields[path]; known {
		return
	}
	c.fields[path] = &SemanticField{Root: root, Component: component}
}

func (c *SemanticFieldCatalog) consume(path string, consumer FieldConsumer) error {
	field, known := c.fields[path]
	if !known {
		return fmt.Errorf(
			"%s %q references %q, which no declaration provides",
			consumer.Kind, consumer.Owner, path)
	}
	field.Consumers = append(field.Consumers, consumer)
	return nil
}

// bindLaws resolves every reference a law makes: what it claims to read, what
// it claims to write, and what its clauses and effects actually touch.
//
// A law that writes a path it never declared in `writes` is refused. Declared
// reads and writes are the law's promise about its own blast radius; an effect
// outside that promise makes the promise worthless.
func (c *SemanticFieldCatalog) bindLaws(realm Realm, componentForms map[ComponentID]ComponentDeclaration) error {
	for _, law := range realm.Laws.Laws {
		owner := string(law.LawID)
		entropyStreams, err := lawEntropyStreams(law)
		if err != nil {
			return err
		}
		if len(entropyStreams) > 1 {
			return fmt.Errorf("law %q requires %d entropy streams in one consuming deed", owner, len(entropyStreams))
		}

		declaredReads := make(map[string]bool, len(law.Reads))
		for _, read := range law.Reads {
			canonical, err := canonicalPath(read)
			if err != nil {
				return fmt.Errorf("law-read %q references %q: %w", owner, read, err)
			}
			if declaredReads[canonical] {
				return fmt.Errorf("law %q declares read %q more than once after canonicalization", owner, canonical)
			}
			if err := c.bindPath(read, FieldConsumer{Kind: "law-read", Owner: owner}); err != nil {
				return err
			}
			declaredReads[canonical] = true
		}

		declaredWrites := make(map[string]bool, len(law.Writes))
		for _, write := range law.Writes {
			canonical, err := canonicalPath(write)
			if err != nil {
				return fmt.Errorf("law-write %q references %q: %w", owner, write, err)
			}
			if declaredWrites[canonical] {
				return fmt.Errorf("law %q declares write %q more than once after canonicalization", owner, canonical)
			}
			if err := c.bindPath(write, FieldConsumer{Kind: "law-write", Owner: owner}); err != nil {
				return err
			}
			declaredWrites[canonical] = true
		}

		// A clause may only test what the law declared it reads. Otherwise a
		// law's recorded causes would omit a value that decided its outcome,
		// and the ledger's "why" would be incomplete.
		clausePaths := make([]string, 0)
		if err := gatherClausePaths(law.Precondition, &clausePaths); err != nil {
			return fmt.Errorf("law %q precondition: %w", owner, err)
		}
		preconditionPaths := len(clausePaths)
		for _, invariant := range law.Invariants {
			if err := gatherClausePaths(invariant, &clausePaths); err != nil {
				return fmt.Errorf("law %q invariant: %w", owner, err)
			}
		}
		for index, path := range clausePaths {
			consumer := FieldConsumer{Kind: "precondition", Owner: owner}
			if err := c.bindPath(path, consumer); err != nil {
				return err
			}
			canonical, _ := canonicalPath(path)
			if !declaredReads[canonical] && (index < preconditionPaths || !declaredWrites[canonical]) {
				return fmt.Errorf(
					"law %q tests %q without declaring it read",
					owner, path)
			}
		}
		if err := c.bindClauseKinds(law.Precondition, owner); err != nil {
			return err
		}
		for _, invariant := range law.Invariants {
			if err := c.bindClauseKinds(invariant, owner); err != nil {
				return err
			}
		}

		realizedWrites := make(map[string]bool, len(law.Effects))
		for index, effect := range law.Effects {
			consumer := FieldConsumer{
				Kind:  "effect",
				Owner: fmt.Sprintf("%s effect %d", owner, index),
			}
			if err := c.bindPath(effect.Path, consumer); err != nil {
				return err
			}
			canonical, _ := canonicalPath(effect.Path)
			if !declaredWrites[canonical] {
				return fmt.Errorf(
					"law %q writes %q through an effect without declaring it written",
					owner, effect.Path)
			}
			if realizedWrites[canonical] {
				return fmt.Errorf(
					"law %q targets %q through more than one effect after canonicalization",
					owner, canonical)
			}
			// Both add and decrement read the target's current value before
			// writing it back. A law whose outcome depends on a value outside
			// its declared read surface would leave the ledger's recorded
			// causes incomplete, so that value must be declared read.
			if (effect.Op == "add" || effect.Op == "decrement") && !declaredReads[canonical] {
				action := "adds to"
				if effect.Op == "decrement" {
					action = "decrements"
				}
				return fmt.Errorf(
					"law %q %s %q without declaring it read",
					owner, action, effect.Path)
			}
			realizedWrites[canonical] = true
			if err := c.bindEffectValue(law, effect, componentForms); err != nil {
				return err
			}
		}
		for _, write := range law.Writes {
			canonical, _ := canonicalPath(write)
			if !realizedWrites[canonical] {
				return fmt.Errorf("law %q declares write %q without an executable effect", owner, write)
			}
		}
	}
	return nil
}

// bindEffectValue checks that a literal effect value fits the component it is
// written into. An indirect value (`{"from": ...}`) names its source, which
// must be a source this aion can actually supply.
func (c *SemanticFieldCatalog) bindEffectValue(
	law LawDeclaration,
	effect Effect,
	componentForms map[ComponentID]ComponentDeclaration,
) error {
	if len(effect.Value) == 0 {
		return nil
	}
	canonical, err := canonicalPath(effect.Path)
	if err != nil {
		return fmt.Errorf("law %q effect on %q: %w", law.LawID, effect.Path, err)
	}
	field, addressed := c.fields[canonical]
	if !addressed {
		return fmt.Errorf(
			"law %q writes %q, which no declaration provides", law.LawID, effect.Path)
	}
	component, declared := componentForms[field.Component]
	if !declared {
		return fmt.Errorf("law %q writes undeclared component %q", law.LawID, field.Component)
	}

	source, indirect, err := indirectSource(effect.Value)
	if err != nil {
		return fmt.Errorf("law %q effect on %q: %w", law.LawID, effect.Path, err)
	}
	if indirect {
		return c.bindIndirectSource(law, effect, source, component)
	}
	if err := component.SanctifyValueIn(effect.Value, c.rulebook, c.values); err != nil {
		return fmt.Errorf("law %q writes %q: %w", law.LawID, effect.Path, err)
	}
	return nil
}

// bindIndirectSource resolves `{"from": "..."}` against the only origins a
// v0.1 aion may draw from: the submitted intent, an audited entropy draw, a
// declared law implementation, or a declared observation projection.
func (c *SemanticFieldCatalog) bindIndirectSource(
	law LawDeclaration,
	effect Effect,
	source string,
	target ComponentDeclaration,
) error {
	root, name, hasRoot := strings.Cut(source, ".")
	if hasRoot {
		switch root {
		case IntentRole:
			if len(law.Governs) == 0 {
				return fmt.Errorf("law %q effect on %q draws from %q without a governing verb",
					law.LawID, effect.Path, source)
			}
			if name == "self-id" {
				return requireSourceKind(law, effect, source, ValueID, target.Kind)
			}
			for _, verbID := range law.Governs {
				verb, declared := c.verbs[verbID]
				argument, supplied := verbArgument(verb, name)
				if !declared || !supplied {
					return fmt.Errorf(
						"law %q effect on %q draws from %q, which verb %q does not declare",
						law.LawID, effect.Path, source, verbID)
				}
				if err := requireSourceKind(law, effect, source, argument.Kind, target.Kind); err != nil {
					return err
				}
			}
			return nil
		case "entropy":
			if _, declared := c.streams[StreamID(name)]; declared {
				return requireSourceKind(law, effect, source, ValueInt, target.Kind)
			}
			return fmt.Errorf("law %q effect on %q draws from %q, which this aion does not supply",
				law.LawID, effect.Path, source)
		case "observation-profile":
			if _, declared := c.profiles[ProfileID(name)]; declared {
				return nil
			}
			return fmt.Errorf("law %q effect on %q draws from %q, which this aion does not supply",
				law.LawID, effect.Path, source)
		}
	}

	// A bare implementation reference is how a law names its own computed
	// output. It must be this law's implementation, not merely one declared by
	// another law in the same aion.
	if law.Implementation == source {
		return nil
	}
	return fmt.Errorf(
		"law %q effect on %q draws from %q, which this aion does not supply",
		law.LawID, effect.Path, source)
}

func verbArgument(verb VerbDeclaration, name string) (ArgumentDeclaration, bool) {
	for _, argument := range verb.Arguments {
		if argument.Name == name {
			return argument, true
		}
	}
	return ArgumentDeclaration{}, false
}

func requireSourceKind(
	law LawDeclaration,
	effect Effect,
	source string,
	sourceKind, targetKind ValueKind,
) error {
	if sourceKind == targetKind {
		return nil
	}
	return fmt.Errorf("law %q effect on %q draws %s %q into %s component",
		law.LawID, effect.Path, sourceKind, source, targetKind)
}

// bindGaze resolves every field a gaze profile projects. A profile that reads
// an address no declaration provides would let a resident perceive fiction.
func (c *SemanticFieldCatalog) bindGaze(realm Realm) error {
	for _, profile := range realm.Observation.Profiles {
		for _, field := range profile.Fields {
			consumer := FieldConsumer{
				Kind:  "gaze",
				Owner: string(profile.ProfileID) + "." + field.Name,
			}
			if err := c.bindPath(field.SourcePath, consumer); err != nil {
				return err
			}
		}
	}
	return nil
}

// bindDrivers proves that every value deciding exogenous pressure exists.
func (c *SemanticFieldCatalog) bindDrivers(realm Realm) error {
	verbs := make(map[VerbID]VerbDeclaration, len(realm.Verbs.Verbs))
	for _, verb := range realm.Verbs.Verbs {
		verbs[verb.VerbID] = verb
	}
	laws := make(map[LawID]LawDeclaration, len(realm.Laws.Laws))
	for _, law := range realm.Laws.Laws {
		laws[law.LawID] = law
	}
	for _, driver := range realm.Dynamics.Drivers {
		verb := verbs[driver.Emits]
		streams, err := lawEntropyStreams(laws[verb.GoverningLaw])
		if err != nil {
			return err
		}
		if driver.Entropy != nil {
			streams[*driver.Entropy] = struct{}{}
		}
		if len(streams) > 1 {
			return fmt.Errorf("driver %q requires %d entropy streams in one consuming deed",
				driver.DriverID, len(streams))
		}
		paths := make([]string, 0)
		if err := gatherClausePaths(driver.Trigger, &paths); err != nil {
			return fmt.Errorf("driver %q trigger: %w", driver.DriverID, err)
		}
		for _, path := range paths {
			consumer := FieldConsumer{
				Kind: "driver-trigger", Owner: string(driver.DriverID),
			}
			if err := c.bindPath(path, consumer); err != nil {
				return err
			}
		}
		if err := c.bindClauseKinds(driver.Trigger, string(driver.DriverID)); err != nil {
			return err
		}
	}
	return nil
}

func lawEntropyStreams(law LawDeclaration) (map[StreamID]struct{}, error) {
	streams := make(map[StreamID]struct{})
	for _, effect := range law.Effects {
		source, indirect, err := indirectSource(effect.Value)
		if err != nil {
			return nil, fmt.Errorf("law %q effect on %q: %w", law.LawID, effect.Path, err)
		}
		if !indirect {
			continue
		}
		root, name, rooted := strings.Cut(source, ".")
		if rooted && root == "entropy" {
			streams[StreamID(name)] = struct{}{}
		}
	}
	return streams, nil
}

// bindLifecycle proves that every terminal judgment reads declared truth.
func (c *SemanticFieldCatalog) bindLifecycle(realm Realm) error {
	for _, outcome := range realm.Lifecycle.Outcomes {
		paths := make([]string, 0)
		if err := gatherClausePaths(outcome.Predicate, &paths); err != nil {
			return fmt.Errorf("outcome %q predicate: %w", outcome.OutcomeID, err)
		}
		for _, path := range paths {
			consumer := FieldConsumer{
				Kind: "lifecycle", Owner: string(outcome.OutcomeID),
			}
			if err := c.bindPath(path, consumer); err != nil {
				return err
			}
		}
		if err := c.bindClauseKinds(outcome.Predicate, string(outcome.OutcomeID)); err != nil {
			return err
		}
	}
	return nil
}

// bindRefinements proves that every promised summary constraint has a field.
func (c *SemanticFieldCatalog) bindRefinements(realm Realm) error {
	for _, refinement := range realm.Materialization.Refinements {
		for _, constraint := range refinement.SummaryConstraints {
			consumer := FieldConsumer{
				Kind: "refinement", Owner: string(refinement.RegionID),
			}
			if err := c.bindPath(constraint.Path, consumer); err != nil {
				return err
			}
		}
	}
	return nil
}

// bindPath resolves one authored path against the catalog.
//
// A declared entity address uses `entities.<entity_id>.<component_id>`;
// `subject.<component_id>` and `intent.<argument>` address the acting
// incarnation and its submitted intent, respectively.
// The catalog stores each address under its canonical path, so the authored
// text is normalised to that form before resolution.
func (c *SemanticFieldCatalog) bindPath(path string, consumer FieldConsumer) error {
	canonical, err := canonicalPath(path)
	if err != nil {
		return fmt.Errorf("%s %q references %q: %w", consumer.Kind, consumer.Owner, path, err)
	}

	// Submitted intent is not authoritative state. Indirect intent sources are
	// bound against the governing verb by bindIndirectSource.
	if strings.HasPrefix(canonical, IntentRole+".") {
		return fmt.Errorf(
			"%s %q references %q, but submitted intent is not authoritative state",
			consumer.Kind, consumer.Owner, path)
	}
	if canonical == SubjectSelfIDPath || canonical == SubjectIncarnationIDPath {
		if !c.residentIDs {
			return fmt.Errorf(
				"%s %q references %q without a declared resident binding",
				consumer.Kind, consumer.Owner, path)
		}
		if consumer.Kind == "law-write" || consumer.Kind == "effect" {
			return fmt.Errorf(
				"%s %q references %q, but protocol identity is read-only",
				consumer.Kind, consumer.Owner, path)
		}
		return nil
	}
	if canonical == WorldRole+".time" {
		if consumer.Kind == "law-write" || consumer.Kind == "effect" {
			return fmt.Errorf(
				"%s %q references %q, but the protocol clock is read-only",
				consumer.Kind, consumer.Owner, path)
		}
		return nil
	}
	root := rootOf(canonical)
	_, incarnate := c.roots[root]
	_, latent := c.regions[root]
	if !incarnate && !latent {
		return fmt.Errorf(
			"%s %q references root %q, which no entity, region, embodiment, or role declares",
			consumer.Kind, consumer.Owner, root)
	}
	return c.consume(canonical, consumer)
}

// canonicalPath normalises one authored address to the form the catalog stores.
//
// Accept both entity address spellings, `entities.<entity_id>.<component_id>`
// and `<entity_id>.<component_id>`, and normalise both to the explicit form
// so existing declarations keep working. A root must resolve during binding.
//
// Roles are always two segments: `subject.<component_id>` addresses the acting
// incarnation, `intent.<argument>` the submitted will.
func canonicalPath(path string) (string, error) {
	segments := strings.Split(path, ".")
	for _, segment := range segments {
		if segment == "" {
			return "", errNotAnAddress
		}
	}

	switch {
	case segments[0] == entitiesRoot:
		if len(segments) != 3 {
			return "", errNotAnAddress
		}
		return path, nil

	case segments[0] == SubjectRole || segments[0] == IntentRole:
		if len(segments) != 2 {
			return "", errNotAnAddress
		}
		return path, nil

	case segments[0] == WorldRole:
		if len(segments) != 2 || segments[1] != "time" {
			return "", fmt.Errorf("%w; the world pseudo-surface admits only world.time", errNotAnAddress)
		}
		return path, nil

	case len(segments) == 2:
		// A bare `<entity_id>.<component_id>` address.
		return entitiesRoot + "." + path, nil

	default:
		return "", errNotAnAddress
	}
}

// CanonicalAddress normalises one declared state path to the single explicit
// form the runtime addresses state by, and refuses pseudo-surfaces. The
// authoritative store keys itself by this form, so that a law
// writing `catchment.drainage-mm` and a checkpoint bearing
// `entities.catchment.drainage-mm` are known to speak of one place, and a
// third spelling can never quietly become a second place.
func CanonicalAddress(path string) (string, error) {
	canonical, err := canonicalPath(path)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(canonical, WorldRole+".") {
		return "", errNotAnAddress
	}
	return canonical, nil
}

// AddressRoot names the bearer an address speaks of: the entity id, or the
// role. The address must already be canonical.
func AddressRoot(canonical string) string {
	return rootOf(canonical)
}

// rootOf names the addressed bearer: the entity id, or the role.
func rootOf(canonical string) string {
	segments := strings.Split(canonical, ".")
	if segments[0] == entitiesRoot {
		return segments[1]
	}
	return segments[0]
}

// indirectSource reads an effect value that names where its content comes from
// rather than stating it. The shape is exactly `{"from": "<source>"}`; any
// other object wearing a "from" key is refused, because a half-understood
// indirection would write unexamined content into the world.
func indirectSource(value []byte) (string, bool, error) {
	trimmed := strings.TrimSpace(string(value))
	if !strings.HasPrefix(trimmed, "{") {
		return "", false, nil
	}

	var carrier map[string]json.RawMessage
	if err := json.Unmarshal(value, &carrier); err != nil {
		return "", false, fmt.Errorf("effect value is not a readable object: %w", err)
	}
	raw, carries := carrier["from"]
	if !carries {
		return "", false, nil
	}
	if len(carrier) != 1 {
		return "", false, errors.New(`an indirect effect value carries only "from"`)
	}

	var source string
	if err := json.Unmarshal(raw, &source); err != nil {
		return "", false, errors.New(`"from" must name its source as text`)
	}
	if source == "" {
		return "", false, errors.New(`"from" must name a source`)
	}
	return source, true, nil
}

// bindClauseKinds proves that both sides of every comparison share one
// executable scalar kind. IDs compare as strings on the wire; no other
// coercion is lawful.
func (c *SemanticFieldCatalog) bindClauseKinds(clause Clause, owner string) error {
	switch clause.Op {
	case "eq", "ne", "lt", "lte", "gt", "gte":
		if component, present := c.Component(clause.Path); present && c.values.HasReader(component.Kind, c.rulebook) {
			return fmt.Errorf("clause %q compares reader-bound kind %q, which has no comparison contract", owner, component.Kind)
		}
	}
	compared, carries, err := clause.ComparedPath()
	if err != nil {
		return fmt.Errorf("clause %q: %w", owner, err)
	}
	if carries {
		left, err := c.comparisonKind(clause.Path)
		if err != nil {
			return fmt.Errorf("clause %q compares %q: %w", owner, clause.Path, err)
		}
		right, err := c.comparisonKind(compared)
		if err != nil {
			return fmt.Errorf("clause %q compares from %q: %w", owner, compared, err)
		}
		if left != right {
			return fmt.Errorf("clause %q compares %s path %q with %s path %q",
				owner, left, clause.Path, right, compared)
		}
	}
	for _, argument := range clause.Args {
		if err := c.bindClauseKinds(argument, owner); err != nil {
			return err
		}
	}
	return nil
}

func (c *SemanticFieldCatalog) comparisonKind(path string) (ValueKind, error) {
	canonical, err := canonicalPath(path)
	if err != nil {
		return "", err
	}
	switch canonical {
	case WorldRole + ".time":
		return ValueInt, nil
	case SubjectSelfIDPath, SubjectIncarnationIDPath:
		if !c.residentIDs {
			return "", errors.New("reserved subject identity has no declared resident binding")
		}
		return ValueString, nil
	}
	field, declared := c.fields[canonical]
	if !declared {
		return "", fmt.Errorf("path %q has no declared component", path)
	}
	component, declared := c.components[field.Component]
	if !declared {
		return "", fmt.Errorf("path %q has no component schema", path)
	}
	if _, err := c.values.AddedKinds(c.rulebook); err != nil {
		return "", err
	}
	switch component.Kind {
	case ValueBool, ValueInt, ValueString:
		return component.Kind, nil
	case ValueID:
		return ValueString, nil
	case ValueObject:
		return "", fmt.Errorf("path %q has non-comparable kind %q", path, component.Kind)
	}
	if err := c.values.admitKind(component.Kind, c.rulebook); err != nil {
		return "", fmt.Errorf("path %q has non-comparable kind %q: %w", path, component.Kind, err)
	}
	if c.values.HasReader(component.Kind, c.rulebook) {
		return "", fmt.Errorf("path %q has non-comparable kind %q", path, component.Kind)
	}
	return component.Kind, nil
}

// gatherClausePaths collects every path a clause tree touches, including the
// source carried by a path-to-path comparison.
func gatherClausePaths(clause Clause, into *[]string) error {
	if clause.Path != "" {
		*into = append(*into, clause.Path)
	}
	compared, carries, err := clause.ComparedPath()
	if err != nil {
		return err
	}
	if carries {
		*into = append(*into, compared)
	}
	for _, argument := range clause.Args {
		if err := gatherClausePaths(argument, into); err != nil {
			return err
		}
	}
	return nil
}

// Values returns the immutable admission context retained by this catalog.
func (c SemanticFieldCatalog) Values() ValueContext { return c.values }
