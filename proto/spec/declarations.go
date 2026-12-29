package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ValueKind is the closed scalar shape understood by the v0.1 interpreter.
// The five floor kinds belong to the table; a book may add kinds beyond them.
type ValueKind string

const (
	ValueBool   ValueKind = "bool"
	ValueInt    ValueKind = "int"
	ValueString ValueKind = "string"
	ValueID     ValueKind = "id"
	ValueObject ValueKind = "object"
)

// ValueQuantity is a kind a book may add. It is not one of the five floor kinds.
const ValueQuantity ValueKind = "quantity"

// kindsAddedByBook is the closed set of kinds a book adds beyond the floor,
// keyed by the book. Origin-realm adds nothing; origin-terra adds quantity,
// and a book known only by name adds nothing. Quantity's recoverer is
// registered independently; a book that wants the kind must enter itself.
// There is no widening of an installed book in place.
var kindsAddedByBook = map[string][]ValueKind{
	RulebookTerra: {ValueQuantity},
}

// addedKindRecoverers is how this machine recovers a kind beyond the floor.
// Floor kinds recover in SanctifyValue and are not entered here. Quantity
// recovers here when the declaring book adds that kind; a book that does not
// is refused by name at admission.
var addedKindRecoverers = map[ValueKind]func(ValueKind, json.RawMessage, string) error{
	ValueQuantity: recoverQuantityKind,
}

func recoverQuantityKind(kind ValueKind, value json.RawMessage, book string) error {
	canonical, err := CanonicalValue(value)
	if err != nil {
		return fmt.Errorf("component kind %q: %w", kind, err)
	}
	if _, err := AsQuantity(canonical, book); err != nil {
		return fmt.Errorf("component kind %q: %w", kind, err)
	}
	return nil
}

func isFloorKind(kind ValueKind) bool {
	switch kind {
	case ValueBool, ValueInt, ValueString, ValueID, ValueObject:
		return true
	default:
		return false
	}
}

func addedKindsBy(book string) ([]ValueKind, error) {
	return ValueContext{}.AddedKinds(book)
}

// SanctifyAddedKindValue judges a value whose kind is not on the floor,
// under the book the package declared.
//
// This entry point carries no bound reader, which is the context it always
// carried: it answers from the meanings this build compiled, and refuses a kind
// that only a Host offering could supply. SanctifyAddedKindValueIn is the door
// for a world admitted with such an offering.
func SanctifyAddedKindValue(kind ValueKind, value json.RawMessage, book string) error {
	return ValueContext{}.sanctifyAddedKindValue(kind, value, book)
}

// SanctifyAddedKindValueIn judges a value whose kind is not on the floor, in
// one bound value context.
func SanctifyAddedKindValueIn(
	kind ValueKind,
	value json.RawMessage,
	book string,
	admitted ValueContext,
) error {
	return admitted.sanctifyAddedKindValue(kind, value, book)
}

// RulebookBinding is the optional structural contract a package names for
// its book: a version and the surface that book admits. Omission means there
// is no contract — the package names its book and says nothing more. The
// field is a pointer so an unwritten binding vanishes from the sealed form.
// The optional values descriptor is a further pointer inside this one. It is
// omitted by every older package, so it adds no byte to a seal
// those packages already bear.
type RulebookBinding struct {
	Version string            `json:"version"`
	Surface []string          `json:"surface"`
	Values  *ValuesDescriptor `json:"values,omitempty"`
}

// IdentityDeclaration names and seals one resolved semantic aion.
type IdentityDeclaration struct {
	DeclarationMark
	AionID          RealmID          `json:"aion_id"`
	Name            string           `json:"name"`
	Version         string           `json:"version"`
	ProtocolVersion string           `json:"protocol_version"`
	Rulebook        string           `json:"rulebook,omitempty"`
	RulebookBinding *RulebookBinding `json:"rulebook_binding,omitempty"`
	HashAlgorithm   string           `json:"hash_algorithm"`
	ContentHash     Hash             `json:"content_hash"`
}

// Sanctify admits only identity that this interpreter can bind exactly.
//
// A present rulebook is judged against the set the caller supplies. Omitting
// that set is not a default to the list this build compiled: membership then
// stops rather than answering from that list. An omitted rulebook still
// means the installed Realm version set and does not consult the argument.
func (d IdentityDeclaration) Sanctify(installed ...[]string) error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic {
		return errors.New("identity must be semantic")
	}
	if err := sanctifyName("aion_id", string(d.AionID)); err != nil {
		return err
	}
	if d.Name == "" {
		return errors.New("identity name is required")
	}
	if err := sanctifyVersion("aion version", d.Version); err != nil {
		return err
	}
	if err := SanctifyProtocolVersion(d.ProtocolVersion); err != nil {
		return err
	}
	set, err := installedRulebooksArg(installed)
	if err != nil {
		return err
	}
	if err := SanctifyRulebook(d.Rulebook, set); err != nil {
		return err
	}
	if err := d.RulebookBinding.Sanctify(d.Rulebook); err != nil {
		return err
	}
	if err := d.sanctifyDeclaredValues(); err != nil {
		return err
	}
	if d.HashAlgorithm != "sha256-v1" {
		return fmt.Errorf("hash algorithm %q is unsupported", d.HashAlgorithm)
	}
	return sanctifyHash("content_hash", d.ContentHash)
}

// Sanctify admits a present book contract for form. A nil receiver is
// omission and costs nothing. Matching that contract against a host happens
// at summon, after the seal, the way a law's surface is matched.
func (binding *RulebookBinding) Sanctify(rulebook string) error {
	if binding == nil {
		return nil
	}
	if rulebook == "" {
		return errors.New("rulebook_binding names a contract for no book")
	}
	if binding.Version == "" && len(binding.Surface) == 0 {
		return errors.New("rulebook_binding is present but empty")
	}
	if err := sanctifyVersion("rulebook_binding version", binding.Version); err != nil {
		return err
	}
	if len(binding.Surface) == 0 {
		return errors.New("rulebook_binding names no surface")
	}
	seen := make(map[string]struct{}, len(binding.Surface))
	for _, word := range binding.Surface {
		if word == "" {
			return errors.New("rulebook_binding surface contains an empty word")
		}
		if _, duplicate := seen[word]; duplicate {
			return fmt.Errorf("rulebook_binding surface word %q appears more than once", word)
		}
		seen[word] = struct{}{}
	}
	return binding.Values.Sanctify(rulebook)
}

// declaredValues answers the value descriptor this identity names, or nothing.
// Programmatic nil means omission at both levels: a package that names no book
// contract names no value meaning either.
func (d IdentityDeclaration) declaredValues() *ValuesDescriptor {
	if d.RulebookBinding == nil {
		return nil
	}
	return d.RulebookBinding.Values
}

// sanctifyDeclaredValues binds the descriptor to the protocol that carries it.
// A version written before this opening refuses the field outright rather than
// reading it as an additive convenience it never agreed to.
func (d IdentityDeclaration) sanctifyDeclaredValues() error {
	if d.declaredValues() == nil {
		return nil
	}
	if !ProtocolVersionAdmitsValueReaders(d.ProtocolVersion) {
		return fmt.Errorf(
			"identity: protocol %q carries no values descriptor, yet this aion declares one; "+
				"an aion that names value meanings declares protocol %q",
			d.ProtocolVersion, ProtocolVersionValues)
	}
	return nil
}

// requireDeclaredValuesMatch proves the decoded declaration names exactly the
// meanings the raw presence gate read from the same bytes. A scripture whose
// two readings disagree cannot be admitted under whichever reading happened
// to bind the callables.
func (d IdentityDeclaration) requireDeclaredValuesMatch(raw *ValuesDescriptor) error {
	if !sameValuesDescriptor(raw, d.declaredValues()) {
		return errors.New(
			"decode aion: identity.rulebook_binding.values does not read the same in the " +
				"raw scripture and in the decoded declaration")
	}
	return nil
}

// GenesisCheckpoint binds the state from which every first cause descends.
type GenesisCheckpoint struct {
	Ref        string      `json:"ref"`
	StateHash  Hash        `json:"state_hash"`
	At         WorldMoment `json:"at"`
	Provenance string      `json:"provenance"`
}

// InitialEntity is a fact made authoritative by genesis itself.
type InitialEntity struct {
	EntityID   EntityID                        `json:"entity_id"`
	Archetype  ArchetypeID                     `json:"archetype"`
	Location   LocationID                      `json:"location"`
	Components map[ComponentID]json.RawMessage `json:"components"`
	Provenance string                          `json:"provenance"`
}

// DeclaredResident binds a genesis standing to its body and observation
// profile. This declares an existing identity, not an admission or lease.
type DeclaredResident struct {
	SelfID        SelfID        `json:"self_id"`
	IncarnationID IncarnationID `json:"incarnation_id"`
	MindEpochID   MindEpochID   `json:"mind_epoch_id"`
	EntityID      EntityID      `json:"entity_id"`
	ProfileID     ProfileID     `json:"profile_id"`
}

// GenesisDeclaration establishes roots, entrances, and deterministic seed.
type GenesisDeclaration struct {
	DeclarationMark
	Checkpoint      GenesisCheckpoint  `json:"checkpoint"`
	EntranceAnchors []LocationID       `json:"entrance_anchors"`
	SeedCommitment  Hash               `json:"seed_commitment"`
	InitialEntities []InitialEntity    `json:"initial_entities"`
	Residents       []DeclaredResident `json:"residents,omitempty"`
	// BeginsAt is the one identity in a declared past at which this world
	// begins. It is omitted when there is no declared past. An unknown
	// name is refused. Changing the era is a change of this field, not of
	// the kernel.
	BeginsAt string `json:"begins_at,omitempty"`
}

// Sanctify rejects an origin without a committed root.
func (d GenesisDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || d.Checkpoint.Ref == "" || d.Checkpoint.Provenance == "" {
		return errors.New("genesis requires semantic checkpoint and provenance")
	}
	if err := sanctifyHash("genesis state_hash", d.Checkpoint.StateHash); err != nil {
		return err
	}
	if err := sanctifyHash("seed_commitment", d.SeedCommitment); err != nil {
		return err
	}
	if len(d.EntranceAnchors) == 0 {
		return errors.New("genesis requires an entrance anchor")
	}
	if err := sanctifyUnique("entrance anchor", d.EntranceAnchors); err != nil {
		return err
	}
	entityIDs := make([]EntityID, 0, len(d.InitialEntities))
	for index, entity := range d.InitialEntities {
		entityIDs = append(entityIDs, entity.EntityID)
		if entity.Archetype == "" || entity.Location == "" || entity.Provenance == "" {
			return fmt.Errorf("initial entity %d lacks archetype, location, or provenance", index)
		}
		for component, value := range entity.Components {
			if err := sanctifyName("component", string(component)); err != nil {
				return err
			}
			if err := sanctifyRaw("initial component", value); err != nil {
				return err
			}
		}
	}
	if err := sanctifyUnique("entity_id", entityIDs); err != nil {
		return err
	}

	selfIDs := make([]SelfID, 0, len(d.Residents))
	incarnationIDs := make([]IncarnationID, 0, len(d.Residents))
	mindEpochIDs := make([]MindEpochID, 0, len(d.Residents))
	residentEntities := make([]EntityID, 0, len(d.Residents))
	residentProfiles := make([]ProfileID, 0, len(d.Residents))
	for _, resident := range d.Residents {
		selfIDs = append(selfIDs, resident.SelfID)
		incarnationIDs = append(incarnationIDs, resident.IncarnationID)
		mindEpochIDs = append(mindEpochIDs, resident.MindEpochID)
		residentEntities = append(residentEntities, resident.EntityID)
		residentProfiles = append(residentProfiles, resident.ProfileID)
	}
	if err := sanctifyUnique("resident self_id", selfIDs); err != nil {
		return err
	}
	if err := sanctifyUnique("resident incarnation_id", incarnationIDs); err != nil {
		return err
	}
	if err := sanctifyUnique("resident mind_epoch_id", mindEpochIDs); err != nil {
		return err
	}
	if err := sanctifyUnique("resident entity_id", residentEntities); err != nil {
		return err
	}
	if err := sanctifyUnique("resident profile_id", residentProfiles); err != nil {
		return err
	}
	if d.BeginsAt != "" {
		if err := sanctifyName("begins_at", d.BeginsAt); err != nil {
			return err
		}
	}
	return nil
}

// ComponentDeclaration closes the values a law may read or write.
type ComponentDeclaration struct {
	ComponentID ComponentID     `json:"component_id"`
	Kind        ValueKind       `json:"kind"`
	Minimum     *int64          `json:"minimum,omitempty"`
	Maximum     *int64          `json:"maximum,omitempty"`
	Enum        []string        `json:"enum,omitempty"`
	Default     json.RawMessage `json:"default"`
}

// SanctifyValue binds one canonical value to its declared component shape.
// The book is the one the caller already holds; an omitted book is the floor.
func (d ComponentDeclaration) SanctifyValue(value json.RawMessage, book string) error {
	return d.SanctifyValueIn(value, book, ValueContext{})
}

// OwnAndSanctifyValueIn owns a prospective component value and applies its
// declaration in the given context before the value is stored.
func (d ComponentDeclaration) OwnAndSanctifyValueIn(
	value any,
	book string,
	admitted ValueContext,
) (any, error) {
	owned, err := admitted.OwnValue(d.Kind, value, book)
	if err != nil {
		return nil, err
	}
	if text, ok := owned.(string); d.Kind == ValueString && ok {
		// Ownership established valid UTF-8. A JSON string round trip would
		// return the same text, so apply the same declaration checks directly.
		if _, err := admitted.AddedKinds(book); err != nil {
			return nil, err
		}
		if err := d.sanctifyString(text); err != nil {
			return nil, err
		}
		return owned, nil
	}

	// Canonical ownership already produced a boolean or a signed integer.
	// These types always round-trip through the scalar JSON checks unchanged.
	if _, ok := owned.(bool); d.Kind == ValueBool && ok {
		if _, err := admitted.AddedKinds(book); err != nil {
			return nil, err
		}
		return owned, nil
	}
	if number, ok := owned.(int64); d.Kind == ValueInt && ok {
		if _, err := admitted.AddedKinds(book); err != nil {
			return nil, err
		}
		if err := d.sanctifyInt(number); err != nil {
			return nil, err
		}
		return owned, nil
	}

	rendered, err := CanonicalOwnedBytes(owned)
	if err != nil {
		return nil, err
	}
	if err := d.SanctifyValueIn(rendered, book, admitted); err != nil {
		return nil, err
	}
	return owned, nil
}

// SanctifyValueIn binds one canonical value to its declared component shape in
// one bound value context. A kind whose meaning a Host supplies is judged here
// by that Host's reader; every other kind is judged exactly as before.
func (d ComponentDeclaration) SanctifyValueIn(
	value json.RawMessage,
	book string,
	admitted ValueContext,
) error {
	if err := sanctifyRaw("component value", value); err != nil {
		return err
	}
	if _, err := admitted.AddedKinds(book); err != nil {
		return err
	}
	// encoding/json unmarshals JSON null into every floor scalar as a zero
	// and the kind arms discard it; the other gate already refuses that input.
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return fmt.Errorf("component %q value is null, which is not a value of kind %q", d.ComponentID, d.Kind)
	}
	switch d.Kind {
	case ValueBool:
		var decoded bool
		if err := json.Unmarshal(value, &decoded); err != nil {
			return errors.New("component value is not bool")
		}
	case ValueInt:
		var decoded int64
		if err := json.Unmarshal(value, &decoded); err != nil {
			return errors.New("component value is not int64")
		}
		return d.sanctifyInt(decoded)
	case ValueString, ValueID:
		var decoded string
		if err := json.Unmarshal(value, &decoded); err != nil {
			return errors.New("component value is not string")
		}
		return d.sanctifyString(decoded)
	case ValueObject:
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal(value, &decoded); err != nil || decoded == nil {
			return errors.New("component value is not object")
		}
	default:
		return admitted.sanctifyAddedKindValue(d.Kind, value, book)
	}
	return nil
}

func (d ComponentDeclaration) sanctifyInt(number int64) error {
	if d.Minimum != nil && number < *d.Minimum {
		return fmt.Errorf("component value %d is below minimum %d", number, *d.Minimum)
	}
	if d.Maximum != nil && number > *d.Maximum {
		return fmt.Errorf("component value %d is above maximum %d", number, *d.Maximum)
	}
	return nil
}

func (d ComponentDeclaration) sanctifyString(text string) error {
	if d.Kind == ValueID && text != "" {
		if err := sanctifyName("component id value", text); err != nil {
			return err
		}
	}
	if len(d.Enum) != 0 && !contains(d.Enum, text) {
		return fmt.Errorf("component value %q is outside enum", text)
	}
	return nil
}

// ArchetypeDeclaration names the components an entity must possess.
type ArchetypeDeclaration struct {
	ArchetypeID ArchetypeID   `json:"archetype_id"`
	Required    []ComponentID `json:"required"`
}

// OntologyDeclaration is the closed vocabulary of authoritative state.
type OntologyDeclaration struct {
	DeclarationMark
	Components []ComponentDeclaration `json:"components"`
	Archetypes []ArchetypeDeclaration `json:"archetypes"`
}

// Sanctify rejects unconstrained semantic state. The book is the one the
// caller already holds; an omitted book is the floor this table already admits.
func (d OntologyDeclaration) Sanctify(book string) error {
	return d.SanctifyIn(book, ValueContext{})
}

// SanctifyIn rejects unconstrained semantic state in one bound value context.
// The kind gate consults that context even when no value has been supplied yet:
// a declaration naming a meaning nobody bound is refused at the declaration.
func (d OntologyDeclaration) SanctifyIn(book string, admitted ValueContext) error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || len(d.Components) == 0 || len(d.Archetypes) == 0 {
		return errors.New("ontology requires semantic components and archetypes")
	}
	if _, err := admitted.AddedKinds(book); err != nil {
		return err
	}
	componentIDs := make([]ComponentID, 0, len(d.Components))
	for _, component := range d.Components {
		componentIDs = append(componentIDs, component.ComponentID)
		if err := admitted.admitKind(component.Kind, book); err != nil {
			return fmt.Errorf("component %q has unknown kind %q", component.ComponentID, component.Kind)
		}
		if component.Minimum != nil && component.Maximum != nil && *component.Minimum > *component.Maximum {
			return fmt.Errorf("component %q has inverted bounds", component.ComponentID)
		}
		if component.Kind != ValueInt && (component.Minimum != nil || component.Maximum != nil) {
			return fmt.Errorf("component %q places numeric bounds on non-integer kind", component.ComponentID)
		}
		if component.Kind != ValueString && component.Kind != ValueID && len(component.Enum) != 0 {
			return fmt.Errorf("component %q places enum on non-string kind", component.ComponentID)
		}
		if err := component.SanctifyValueIn(component.Default, book, admitted); err != nil {
			return fmt.Errorf("component %q: %w", component.ComponentID, err)
		}
	}
	if err := sanctifyUnique("component_id", componentIDs); err != nil {
		return err
	}
	archetypeIDs := make([]ArchetypeID, 0, len(d.Archetypes))
	for _, archetype := range d.Archetypes {
		archetypeIDs = append(archetypeIDs, archetype.ArchetypeID)
		if len(archetype.Required) == 0 {
			return fmt.Errorf("archetype %q requires no components", archetype.ArchetypeID)
		}
		if err := sanctifyUnique("required component", archetype.Required); err != nil {
			return err
		}
		for _, required := range archetype.Required {
			if !contains(componentIDs, required) {
				return fmt.Errorf("archetype %q references unknown component %q", archetype.ArchetypeID, required)
			}
		}
	}
	return sanctifyUnique("archetype_id", archetypeIDs)
}

// Coordinate fixes space to integer millimetres.
type Coordinate struct {
	XMillimetres int64 `json:"x_mm"`
	YMillimetres int64 `json:"y_mm"`
	ZMillimetres int64 `json:"z_mm"`
}

// LocationDeclaration is a named region of legal presence.
type LocationDeclaration struct {
	LocationID LocationID  `json:"location_id"`
	Parent     *LocationID `json:"parent,omitempty"`
	Anchor     Coordinate  `json:"anchor"`
}

// TopologyEdge is a directed path whose traversal is governed by a verb.
type TopologyEdge struct {
	From LocationID `json:"from"`
	To   LocationID `json:"to"`
	Verb VerbID     `json:"verb"`
}

// SpaceDeclaration defines addressable topology and containment.
type SpaceDeclaration struct {
	DeclarationMark
	Unit      string                `json:"unit"`
	Locations []LocationDeclaration `json:"locations"`
	Edges     []TopologyEdge        `json:"edges"`
}

// Sanctify closes every spatial reference.
func (d SpaceDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || d.Unit != "millimetre" || len(d.Locations) == 0 {
		return errors.New("space requires semantic millimetre locations")
	}
	locationIDs := make([]LocationID, 0, len(d.Locations))
	for _, location := range d.Locations {
		locationIDs = append(locationIDs, location.LocationID)
	}
	parents := make(map[LocationID]LocationID, len(d.Locations))
	for _, location := range d.Locations {
		if location.Parent != nil {
			parents[location.LocationID] = *location.Parent
		}
	}
	for _, location := range locationIDs {
		seen := make(map[LocationID]struct{})
		for cursor := location; cursor != ""; cursor = parents[cursor] {
			if _, exists := seen[cursor]; exists {
				return fmt.Errorf("location containment cycle reaches %q", cursor)
			}
			seen[cursor] = struct{}{}
		}
	}
	if err := sanctifyUnique("location_id", locationIDs); err != nil {
		return err
	}
	for _, location := range d.Locations {
		if location.Parent != nil {
			if *location.Parent == location.LocationID || !contains(locationIDs, *location.Parent) {
				return fmt.Errorf("location %q has invalid parent", location.LocationID)
			}
		}
	}
	for index, edge := range d.Edges {
		if !contains(locationIDs, edge.From) || !contains(locationIDs, edge.To) || edge.Verb == "" {
			return fmt.Errorf("edge %d has unresolved endpoint or verb", index)
		}
	}
	return nil
}

// ArgumentDeclaration closes the accepted payload of one verb.
type ArgumentDeclaration struct {
	Name     string    `json:"name"`
	Kind     ValueKind `json:"kind"`
	Required bool      `json:"required"`
}

// VerbDeclaration is the sole resident-shaped route into adjudication.
type VerbDeclaration struct {
	VerbID       VerbID                `json:"verb_id"`
	Arguments    []ArgumentDeclaration `json:"arguments"`
	TargetKind   string                `json:"target_kind"`
	Origins      []IntentOrigin        `json:"origins"`
	GoverningLaw LawID                 `json:"governing_law"`
	Capability   CapabilityID          `json:"capability"`
	TemporalMode string                `json:"temporal_mode"`
}

// VerbsDeclaration enumerates every legal attempt.
type VerbsDeclaration struct {
	DeclarationMark
	Verbs []VerbDeclaration `json:"verbs"`
}

// Sanctify rejects verbs without one declared adjudication route. The book
// is the one the caller already holds; an omitted book is the floor this
// table already admits.
func (d VerbsDeclaration) Sanctify(book string) error {
	return d.SanctifyIn(book, ValueContext{})
}

// SanctifyIn rejects verbs without one declared adjudication route, in one
// bound value context. An argument kind is a distinct gate from a component
// kind, and it asks the same context its own question.
func (d VerbsDeclaration) SanctifyIn(book string, admitted ValueContext) error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || len(d.Verbs) == 0 {
		return errors.New("verbs requires at least one semantic verb")
	}
	if _, err := admitted.AddedKinds(book); err != nil {
		return err
	}
	verbIDs := make([]VerbID, 0, len(d.Verbs))
	for _, verb := range d.Verbs {
		verbIDs = append(verbIDs, verb.VerbID)
		if verb.GoverningLaw == "" || verb.Capability == "" {
			return fmt.Errorf("verb %q lacks law or capability", verb.VerbID)
		}
		switch verb.TargetKind {
		case "none", "entity", "location", "artifact":
		default:
			return fmt.Errorf("verb %q has unknown target kind %q", verb.VerbID, verb.TargetKind)
		}
		switch verb.TemporalMode {
		case "instant", "sustained", "periodic", "reactive":
		default:
			return fmt.Errorf("verb %q has unknown temporal mode %q", verb.VerbID, verb.TemporalMode)
		}
		if len(verb.Origins) == 0 {
			return fmt.Errorf("verb %q has no permitted origins", verb.VerbID)
		}
		for _, origin := range verb.Origins {
			if err := origin.Sanctify(); err != nil {
				return fmt.Errorf("verb %q: %w", verb.VerbID, err)
			}
		}
		argumentNames := make([]string, 0, len(verb.Arguments))
		for _, argument := range verb.Arguments {
			argumentNames = append(argumentNames, argument.Name)
			if argument.Name == "self-id" {
				return fmt.Errorf("verb %q declares reserved intent argument %q", verb.VerbID, argument.Name)
			}
			if isFloorKind(argument.Kind) {
				continue
			}
			if err := admitted.admitKind(argument.Kind, book); err != nil {
				return fmt.Errorf("verb %q has unknown argument kind %q", verb.VerbID, argument.Kind)
			}
		}
		if err := sanctifyUnique("argument", argumentNames); err != nil {
			return err
		}
	}
	return sanctifyUnique("verb_id", verbIDs)
}

// Effect is one normalized authoritative mutation.
type Effect struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value,omitempty"`
}

// LawDeclaration binds state, verbs, and a versioned implementation.
type LawDeclaration struct {
	LawID          LawID    `json:"law_id"`
	Version        string   `json:"version"`
	Implementation string   `json:"implementation"`
	Governs        []VerbID `json:"governs"`
	Reads          []string `json:"reads"`
	Writes         []string `json:"writes"`
	DependsOn      []LawID  `json:"depends_on"`
	Precondition   Clause   `json:"precondition"`
	Effects        []Effect `json:"effects"`
	Invariants     []Clause `json:"invariants"`
}

// LawsDeclaration contains every executable canon selected by the aion.
type LawsDeclaration struct {
	DeclarationMark
	Laws []LawDeclaration `json:"laws"`
}

// Sanctify rejects prose posing as law.
func (d LawsDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || len(d.Laws) == 0 {
		return errors.New("laws requires at least one semantic law")
	}
	lawIDs := make([]LawID, 0, len(d.Laws))
	for _, law := range d.Laws {
		lawIDs = append(lawIDs, law.LawID)
		if err := sanctifyVersion("law version", law.Version); err != nil {
			return fmt.Errorf("law %q: %w", law.LawID, err)
		}
		if law.Implementation == "" || len(law.Reads) == 0 || len(law.Writes) == 0 {
			return fmt.Errorf("law %q lacks implementation, reads, or writes", law.LawID)
		}
		if err := law.Precondition.Sanctify(); err != nil {
			return fmt.Errorf("law %q precondition: %w", law.LawID, err)
		}
		if len(law.Effects) == 0 {
			return fmt.Errorf("law %q has no effects", law.LawID)
		}
		for _, effect := range law.Effects {
			switch effect.Op {
			case "set", "add", "decrement", "remove":
			default:
				return fmt.Errorf("law %q has unknown effect %q", law.LawID, effect.Op)
			}
			if effect.Path == "" || (effect.Op != "remove" && len(effect.Value) == 0) {
				return fmt.Errorf("law %q has incomplete effect", law.LawID)
			}
		}
		for index := range law.Invariants {
			if err := law.Invariants[index].Sanctify(); err != nil {
				return fmt.Errorf("law %q invariant %d: %w", law.LawID, index, err)
			}
		}
	}
	if err := sanctifyUnique("law_id", lawIDs); err != nil {
		return err
	}
	for _, law := range d.Laws {
		for _, dependency := range law.DependsOn {
			if dependency == law.LawID || !contains(lawIDs, dependency) {
				return fmt.Errorf("law %q has invalid dependency %q", law.LawID, dependency)
			}
		}
	}
	state := make(map[LawID]uint8, len(d.Laws))
	dependencies := make(map[LawID][]LawID, len(d.Laws))
	for _, law := range d.Laws {
		dependencies[law.LawID] = law.DependsOn
	}
	var visit func(LawID) error
	visit = func(law LawID) error {
		switch state[law] {
		case 1:
			return fmt.Errorf("law dependency cycle reaches %q", law)
		case 2:
			return nil
		}
		state[law] = 1
		for _, dependency := range dependencies[law] {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		state[law] = 2
		return nil
	}
	for _, law := range lawIDs {
		if err := visit(law); err != nil {
			return err
		}
	}
	return nil
}

// WorldClock fixes the integer cadence of authoritative time.
type WorldClock struct {
	Unit        string      `json:"unit"`
	Nanoseconds uint64      `json:"nanoseconds_per_moment"`
	Start       WorldMoment `json:"start"`
	End         WorldMoment `json:"end"`
}

// Chronostratum indexes history without changing physics.
type Chronostratum struct {
	ChronostratumID ChronostratumID `json:"chronostratum_id"`
	Start           WorldMoment     `json:"start"`
	End             WorldMoment     `json:"end"`
	CheckpointRef   string          `json:"checkpoint_ref"`
}

// SimulationRegime changes resolution while preserving semantic equivalence.
type SimulationRegime struct {
	RegimeID    RegimeID    `json:"regime_id"`
	Start       WorldMoment `json:"start"`
	End         WorldMoment `json:"end"`
	StepMoments uint64      `json:"step_moments"`
	Resolution  string      `json:"resolution"`
}

// LawEpoch alone changes the meaning of authoritative law.
type LawEpoch struct {
	LawEpochID  LawEpochID       `json:"law_epoch_id"`
	Start       WorldMoment      `json:"start"`
	LawVersions map[LawID]string `json:"law_versions"`
}

// TimeDeclaration separates history, computation, and semantic change.
type TimeDeclaration struct {
	DeclarationMark
	Clock             WorldClock         `json:"clock"`
	EntryWindows      []MomentRange      `json:"entry_windows"`
	Chronostrata      []Chronostratum    `json:"chronostrata"`
	SimulationRegimes []SimulationRegime `json:"simulation_regimes"`
	LawEpochs         []LawEpoch         `json:"law_epochs"`
	BookValue         *TimeBookValue     `json:"book_value,omitempty"`
}

// TimeBookValue carries a book's canonical value without interpreting its
// contents as a world clock, a time projection, or a shared geologic type.
type TimeBookValue struct {
	Kind  ValueKind       `json:"kind"`
	Value json.RawMessage `json:"value"`
}

// MomentRange is a closed world-time interval.
type MomentRange struct {
	Start WorldMoment `json:"start"`
	End   WorldMoment `json:"end"`
}

// Sanctify rejects time without a bounded authoritative cadence.
func (d TimeDeclaration) Sanctify() error {
	return d.SanctifyIn(ProtocolVersion, "", ValueContext{})
}

// SanctifyIn judges the clock and any book value in the Realm's one context.
// A caller without a declared version and an exact reader cannot admit the
// optional capability through the older context-free method.
func (d TimeDeclaration) SanctifyIn(version, book string, admitted ValueContext) error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || d.Clock.Unit == "" || d.Clock.Nanoseconds == 0 || d.Clock.Start > d.Clock.End {
		return errors.New("time requires a semantic bounded nonzero clock")
	}
	if len(d.EntryWindows) == 0 || len(d.Chronostrata) == 0 || len(d.SimulationRegimes) == 0 || len(d.LawEpochs) == 0 {
		return errors.New("time requires windows, chronostrata, regimes, and law epochs")
	}
	for _, window := range d.EntryWindows {
		if window.Start > window.End || window.Start < d.Clock.Start || window.End > d.Clock.End {
			return errors.New("entry window lies outside the clock")
		}
	}
	strata := make([]ChronostratumID, 0, len(d.Chronostrata))
	for _, stratum := range d.Chronostrata {
		strata = append(strata, stratum.ChronostratumID)
		if stratum.Start > stratum.End || stratum.CheckpointRef == "" {
			return fmt.Errorf("chronostratum %q is incomplete", stratum.ChronostratumID)
		}
	}
	if err := sanctifyUnique("chronostratum_id", strata); err != nil {
		return err
	}
	regimes := make([]RegimeID, 0, len(d.SimulationRegimes))
	for _, regime := range d.SimulationRegimes {
		regimes = append(regimes, regime.RegimeID)
		if regime.Start > regime.End || regime.StepMoments == 0 || regime.Resolution == "" {
			return fmt.Errorf("simulation regime %q is incomplete", regime.RegimeID)
		}
	}
	if err := sanctifyUnique("regime_id", regimes); err != nil {
		return err
	}
	epochs := make([]LawEpochID, 0, len(d.LawEpochs))
	for _, epoch := range d.LawEpochs {
		epochs = append(epochs, epoch.LawEpochID)
		if len(epoch.LawVersions) == 0 {
			return fmt.Errorf("law epoch %q has no versions", epoch.LawEpochID)
		}
	}
	if err := sanctifyUnique("law_epoch_id", epochs); err != nil {
		return err
	}
	if d.BookValue == nil {
		return nil
	}
	if !ProtocolVersionAdmitsTimeBookValue(version) {
		return fmt.Errorf("protocol %q carries no time.book_value", version)
	}
	if d.BookValue.Kind == "" || len(bytes.TrimSpace(d.BookValue.Value)) == 0 || isJSONNull(d.BookValue.Value) {
		return errors.New("time.book_value requires a nonempty kind and a non-null value")
	}
	if book == "" {
		return errors.New("time.book_value requires a named book and an exact reader")
	}
	if _, held := admitted.reader(d.BookValue.Kind, book); !held {
		return fmt.Errorf("time.book_value kind %q has no exact reader in book %q", d.BookValue.Kind, book)
	}
	return SanctifyAddedKindValueIn(d.BookValue.Kind, d.BookValue.Value, book, admitted)
}

// EntropyStreamDeclaration reserves one semantic domain, range, and budget.
// The parameters are part of the scripture and cannot be chosen at draw time.
type EntropyStreamDeclaration struct {
	StreamID     StreamID `json:"stream_id"`
	Algorithm    string   `json:"algorithm"`
	Budget       uint64   `json:"budget"`
	Domain       string   `json:"domain"`
	Distribution string   `json:"distribution"`
	Minimum      int64    `json:"minimum"`
	Maximum      int64    `json:"maximum"`
}

// DriverDeclaration introduces lawful exogenous pressure.
type DriverDeclaration struct {
	DriverID DriverID     `json:"driver_id"`
	Origin   IntentOrigin `json:"origin"`
	Priority int64        `json:"priority"`
	Cadence  uint64       `json:"cadence_moments"`
	Trigger  Clause       `json:"trigger"`
	Emits    VerbID       `json:"emits"`
	Entropy  *StreamID    `json:"entropy_stream,omitempty"`
}

// DynamicsDeclaration binds drivers, event grammar, and named entropy.
//
// Chance is the 0.1.1 discriminator. The word "none" declares a world in
// which nothing is left to chance; its omission declares a world that names
// its chance in streams. The field is additive and omitempty, so a world that
// leaves it unspoken seals exactly the bytes it sealed before this covenant.
type DynamicsDeclaration struct {
	DeclarationMark
	Chance         string                     `json:"chance,omitempty"`
	EntropyStreams []EntropyStreamDeclaration `json:"entropy_streams"`
	Drivers        []DriverDeclaration        `json:"drivers"`
}

// DeclaresNoChance reports whether this world declared the typed absence of
// chance rather than merely failing to name a stream.
func (d DynamicsDeclaration) DeclaresNoChance() bool { return d.Chance == ChanceNone }

// Sanctify rejects unnamed chance and drivers posing as resident Will.
func (d DynamicsDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic || len(d.Drivers) == 0 {
		return errors.New("dynamics requires at least one semantic driver")
	}
	// The word and the collection exclude each other in both directions. An
	// empty stream set is not a declaration of anything: a world with no
	// chance says so, and a world with chance names it.
	switch d.Chance {
	case ChanceNone:
		if len(d.EntropyStreams) != 0 {
			return errors.New(
				`dynamics chance "none" refuses declared entropy streams; ` +
					`a world with chance omits the chance word and names its streams`)
		}
	case "":
		if len(d.EntropyStreams) == 0 {
			return errors.New(
				`dynamics requires at least one entropy stream; ` +
					`a world with no chance declares chance "none" and names none`)
		}
	default:
		return fmt.Errorf(
			`dynamics chance %q is undeclared; a world with no chance declares "none" `+
				`and names no stream, and a world with chance omits the word`, d.Chance)
	}
	streams := make([]StreamID, 0, len(d.EntropyStreams))
	for _, stream := range d.EntropyStreams {
		streams = append(streams, stream.StreamID)
		if stream.Domain == "" {
			return fmt.Errorf("entropy stream %q has no domain", stream.StreamID)
		}
		if stream.Algorithm != "sha256-counter-v1" ||
			stream.Distribution != "uniform-inclusive-int64-v1" || stream.Budget == 0 {
			return fmt.Errorf("entropy stream %q has unsupported algorithm, distribution, or zero budget", stream.StreamID)
		}
		if stream.Minimum > stream.Maximum {
			return fmt.Errorf("entropy stream %q has inverted range", stream.StreamID)
		}
	}
	if err := sanctifyUnique("stream_id", streams); err != nil {
		return err
	}
	drivers := make([]DriverID, 0, len(d.Drivers))
	for _, driver := range d.Drivers {
		drivers = append(drivers, driver.DriverID)
		if driver.Origin == OriginResidentWill || (driver.Origin != OriginWorldDriver && driver.Origin != OriginBoundary && driver.Origin != OriginAdministrative) {
			return fmt.Errorf("driver %q has forbidden origin %q", driver.DriverID, driver.Origin)
		}
		if driver.Cadence == 0 || driver.Emits == "" {
			return fmt.Errorf("driver %q lacks cadence or emitted verb", driver.DriverID)
		}
		if err := driver.Trigger.Sanctify(); err != nil {
			return fmt.Errorf("driver %q: %w", driver.DriverID, err)
		}
		if driver.Entropy != nil && d.DeclaresNoChance() {
			return fmt.Errorf(
				`driver %q draws entropy in a world that declares chance "none"; `+
					`a driver that draws belongs to a world that names its streams`, driver.DriverID)
		}
		if driver.Entropy != nil && !contains(streams, *driver.Entropy) {
			return fmt.Errorf("driver %q references unknown entropy stream", driver.DriverID)
		}
	}
	return sanctifyUnique("driver_id", drivers)
}

// GazeField projects one authoritative path into a legal perception.
type GazeField struct {
	Name       string          `json:"name"`
	SourcePath string          `json:"source_path"`
	Transform  string          `json:"transform"`
	Visibility VisibilityEdict `json:"visibility_policy"`
}

// GazeProfile binds embodiment to channels and bounded fields.
type GazeProfile struct {
	ProfileID       ProfileID   `json:"profile_id"`
	Channels        []string    `json:"channels"`
	RangeMM         uint64      `json:"range_mm"`
	ExposureDeltaMK *int64      `json:"exposure_delta_mk,omitempty"`
	Fields          []GazeField `json:"fields"`
}

// MemoryEdict declares what legal perception may enter remembrance.
type MemoryEdict struct {
	Mode             string `json:"mode"`
	RequiresReceipt  bool   `json:"requires_receipt"`
	RawLedgerAllowed bool   `json:"raw_ledger_allowed"`
}

// Remembers reports whether this world writes perception into a memory
// substrate at all. Every consumer of the memory seam asks this one question
// so the mode is never read twice with two different meanings.
func (m MemoryEdict) Remembers() bool { return m.Mode == MemoryModeEncodedExperience }

// Sanctify binds the mode and the receipt to each other. The two fields state
// one truth twice, so they must agree in both directions: a world that
// remembers owes a receipt for every delivery, and a world that remembers
// nothing has nothing to receipt. Absence here is the word "none"; an omitted
// or empty mode remains a missing answer.
func (m MemoryEdict) Sanctify() error {
	switch m.Mode {
	case MemoryModeEncodedExperience:
		if !m.RequiresReceipt {
			return errors.New(
				`memory mode "encoded-experience" requires requires_receipt true; ` +
					`a world that remembers nothing declares mode "none" with requires_receipt false`)
		}
	case MemoryModeNone:
		if m.RequiresReceipt {
			return errors.New(
				`memory mode "none" requires requires_receipt false; ` +
					`a world that remembers declares mode "encoded-experience" with requires_receipt true`)
		}
	default:
		return fmt.Errorf(
			`memory mode %q is undeclared; a world that remembers declares "encoded-experience" `+
				`with requires_receipt true, and a world that remembers nothing declares "none" `+
				`with requires_receipt false`, m.Mode)
	}
	if m.RawLedgerAllowed {
		return errors.New("memory policy refuses raw ledger access under either mode")
	}
	return nil
}

// GazeDeclaration defines the Subject Boundary's read side.
//
// Gaze is the 0.1.2 discriminator. The word "none" declares a world that
// nothing watches; its omission declares a world that names its observers.
// The field is additive and omitempty, so a world that leaves it unspoken
// seals exactly the bytes it sealed before this covenant. Speaking the word
// on 0.1.0 or 0.1.1 is refused by identity.
type GazeDeclaration struct {
	DeclarationMark
	Gaze            string        `json:"gaze,omitempty"`
	Profiles        []GazeProfile `json:"profiles"`
	MemoryPolicy    MemoryEdict   `json:"memory_policy"`
	GenesisDelivery string        `json:"genesis_delivery,omitempty"`
}

// DeclaresNoGaze reports whether this world declared that nothing watches
// rather than merely leaving its profiles empty.
func (d GazeDeclaration) DeclaresNoGaze() bool { return d.Gaze == GazeNone }

// Sanctify rejects omniscient or unreceipted perception.
func (d GazeDeclaration) Sanctify() error {
	if d.GenesisDelivery != "" && d.GenesisDelivery != GenesisDeliveryAllDeclared {
		return fmt.Errorf("observation.genesis_delivery %q is unknown", d.GenesisDelivery)
	}
	if d.GenesisDelivery != "" && d.DeclaresNoGaze() {
		return errors.New("observation.genesis_delivery contradicts gaze none")
	}
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic {
		return errors.New("observation must be semantic")
	}
	// The word and the collection exclude each other in both directions. An
	// empty profile list is not a declaration that nothing watches: a world
	// with no watcher says so, and a world with watchers names them.
	switch d.Gaze {
	case GazeNone:
		if len(d.Profiles) != 0 {
			return errors.New(
				`observation gaze "none" refuses declared profiles; ` +
					`a world with watchers omits the gaze word and names its profiles`)
		}
	case "":
		if len(d.Profiles) == 0 {
			return errors.New(
				`observation requires semantic profiles; ` +
					`a world with no watcher declares gaze "none" and names none`)
		}
	default:
		return fmt.Errorf(
			`observation gaze %q is undeclared; a world with no watcher declares "none" `+
				`and names no profile, and a world with watchers omits the word`, d.Gaze)
	}
	if err := d.MemoryPolicy.Sanctify(); err != nil {
		return err
	}
	profiles := make([]ProfileID, 0, len(d.Profiles))
	for _, profile := range d.Profiles {
		profiles = append(profiles, profile.ProfileID)
		if len(profile.Channels) == 0 || len(profile.Fields) == 0 {
			return fmt.Errorf("observation profile %q is empty", profile.ProfileID)
		}
		fields := make([]string, 0, len(profile.Fields))
		for _, field := range profile.Fields {
			fields = append(fields, field.Name)
			if field.SourcePath == "" || field.Transform == "" {
				return fmt.Errorf("observation field %q is incomplete", field.Name)
			}
			if err := field.Visibility.Sanctify(); err != nil {
				return fmt.Errorf("observation field %q: %w", field.Name, err)
			}
		}
		if err := sanctifyUnique("observation field", fields); err != nil {
			return err
		}
	}
	return sanctifyUnique("profile_id", profiles)
}

// LifeTransition is an allowed forward change in incarnation state.
type LifeTransition struct {
	From LifeState `json:"from"`
	To   LifeState `json:"to"`
	Law  LawID     `json:"law"`
}

// TerminalOutcome maps one predicate to one explicit disposition.
type TerminalOutcome struct {
	OutcomeID    OutcomeID   `json:"outcome_id"`
	Predicate    Clause      `json:"predicate"`
	Disposition  Disposition `json:"disposition"`
	WorldPolicy  string      `json:"world_policy"`
	BodyPolicy   string      `json:"body_policy"`
	MemoryPolicy string      `json:"memory_policy"`
	ExportPolicy string      `json:"export_policy"`
	Priority     int64       `json:"priority"`
}

// DestinyDeclaration defines incarnation and run terminal automata.
//
// Terminal is the 0.1.1 discriminator. The word "none" declares a world whose
// life has no terminal automaton at all; its omission declares a world that
// names its edges and its endings. An incarnation still begins somewhere
// under either word, so the initial state is always required.
type DestinyDeclaration struct {
	DeclarationMark
	Terminal     string            `json:"terminal,omitempty"`
	InitialState LifeState         `json:"initial_state"`
	Transitions  []LifeTransition  `json:"transitions"`
	Outcomes     []TerminalOutcome `json:"outcomes"`
}

// DeclaresNoTerminal reports whether this world declared the typed absence of
// a terminal automaton rather than merely leaving its outcomes empty.
func (d DestinyDeclaration) DeclaresNoTerminal() bool { return d.Terminal == TerminalNone }

// Sanctify rejects terminal prose without executable disposition.
func (d DestinyDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic {
		return errors.New("lifecycle must be semantic")
	}
	// The word and the automaton exclude each other in both directions. Empty
	// transitions are not a declaration that life has no ending.
	switch d.Terminal {
	case TerminalNone:
		if len(d.Transitions) != 0 || len(d.Outcomes) != 0 {
			return errors.New(
				`lifecycle terminal "none" refuses transitions and outcomes; ` +
					`a world with an ending omits the terminal word and names both`)
		}
	case "":
		if len(d.Transitions) == 0 || len(d.Outcomes) == 0 {
			return errors.New(
				`lifecycle requires an initial state, transitions, and outcomes; ` +
					`a world with no terminal automaton declares terminal "none" and names neither`)
		}
	default:
		return fmt.Errorf(
			`lifecycle terminal %q is undeclared; a world with no terminal automaton `+
				`declares "none", and a world with an ending omits the word`, d.Terminal)
	}
	if err := d.InitialState.Sanctify(); err != nil {
		return err
	}
	for _, transition := range d.Transitions {
		if err := transition.From.Sanctify(); err != nil {
			return err
		}
		if err := transition.To.Sanctify(); err != nil {
			return err
		}
		if !transition.From.MayBecome(transition.To) || transition.Law == "" {
			return errors.New("life transition must follow a protocol edge under law")
		}
	}
	outcomes := make([]OutcomeID, 0, len(d.Outcomes))
	for _, outcome := range d.Outcomes {
		outcomes = append(outcomes, outcome.OutcomeID)
		if err := outcome.Predicate.Sanctify(); err != nil {
			return fmt.Errorf("outcome %q: %w", outcome.OutcomeID, err)
		}
		if err := outcome.Disposition.Sanctify(); err != nil {
			return fmt.Errorf("outcome %q: %w", outcome.OutcomeID, err)
		}
		if outcome.WorldPolicy == "" || outcome.BodyPolicy == "" || outcome.MemoryPolicy == "" || outcome.ExportPolicy == "" {
			return fmt.Errorf("outcome %q lacks a terminal policy", outcome.OutcomeID)
		}
	}
	return sanctifyUnique("outcome_id", outcomes)
}

// ThresholdDeclaration defines import, admission, and export without merging ledgers.
//
// Entry is the 0.1.2 discriminator. The word "none" declares a world that
// admits nobody; its omission declares a world that names its admission
// policy. The field is additive and omitempty, so a world that leaves it
// unspoken seals exactly the bytes it sealed before this covenant. Speaking
// the word on 0.1.0 or 0.1.1 is refused by identity.
type ThresholdDeclaration struct {
	DeclarationMark
	Entry     string         `json:"entry,omitempty"`
	Admission AdmissionEdict `json:"admission"`
	Export    ExportEdict    `json:"export"`
}

// DeclaresNoEntry reports whether this world declared that nobody arrives
// rather than merely leaving its admission edict empty.
func (d ThresholdDeclaration) DeclaresNoEntry() bool { return d.Entry == EntryNone }

// Sanctify rejects a boundary without explicit memory and artifact judgment.
func (d ThresholdDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic {
		return errors.New("boundary must be semantic")
	}
	// The word and the policy exclude each other in both directions. An
	// empty admission edict is not a declaration that nobody arrives: a
	// world that admits nobody says so, and a world that admits arrivals
	// names its policy.
	switch d.Entry {
	case EntryNone:
		if admissionEdictDeclared(d.Admission) {
			return errors.New(
				`boundary entry "none" refuses a declared admission edict; ` +
					`a world that admits arrivals omits the entry word and names its policy`)
		}
	case "":
		if !admissionEdictDeclared(d.Admission) {
			return errors.New(
				`boundary requires an admission edict; ` +
					`a world that admits nobody declares entry "none" and names none`)
		}
		if err := d.Admission.Sanctify(); err != nil {
			return err
		}
	default:
		return fmt.Errorf(
			`boundary entry %q is undeclared; a world that admits nobody declares "none" `+
				`and names no admission, and a world that admits arrivals omits the word`, d.Entry)
	}
	return d.Export.Sanctify()
}

// admissionEdictDeclared reports whether the edict names any policy at all.
// A zero edict is not a declaration: the word "none" is.
func admissionEdictDeclared(edict AdmissionEdict) bool {
	return edict.PolicyID != "" ||
		edict.MemoryMode != "" ||
		edict.DestinationArchetype != "" ||
		edict.DestinationProfile != "" ||
		edict.EntranceAnchor != "" ||
		edict.CreateLocalBody ||
		edict.RequireExclusiveLease ||
		len(edict.AllowedOriginAions) != 0 ||
		len(edict.AllowedCapabilities) != 0 ||
		len(edict.CredentialKinds) != 0 ||
		edict.ArtifactPolicy.Mode != "" ||
		len(edict.ArtifactPolicy.AllowedKinds) != 0
}

// SubstanceDeclaration governs detail beneath committed summaries.
//
// Substance is the 0.1.1 discriminator. The word "genesis-complete" declares
// a world whose creation left nothing latent, so no generator may ever run;
// its omission declares a world with a materialization frontier.
type SubstanceDeclaration struct {
	DeclarationMark
	Substance      string                 `json:"substance,omitempty"`
	Regions        []RegionSubstance      `json:"regions"`
	Refinements    []RefinementCommitment `json:"refinements"`
	TemporaryState TemporaryStateEdict    `json:"temporary_state"`
}

// DeclaresGenesisComplete reports whether this world declared that creation
// is already complete rather than merely leaving its regions empty.
func (d SubstanceDeclaration) DeclaresGenesisComplete() bool {
	return d.Substance == SubstanceGenesisComplete
}

// Sanctify rejects causal detail without projection proof.
func (d SubstanceDeclaration) Sanctify() error {
	if err := d.DeclarationMark.Sanctify(); err != nil {
		return err
	}
	if !d.Semantic {
		return errors.New("materialization must be semantic")
	}
	// The word and the frontier exclude each other in both directions. Empty
	// regions are not a declaration that creation is finished.
	switch d.Substance {
	case SubstanceGenesisComplete:
		if len(d.Regions) != 0 || len(d.Refinements) != 0 {
			return errors.New(
				`materialization "genesis-complete" refuses regions and refinements; ` +
					`a world with latent detail omits the substance word and names both`)
		}
	case "":
		if len(d.Regions) == 0 || len(d.Refinements) == 0 {
			return errors.New(
				`materialization requires semantic regions and refinements; ` +
					`a world whose creation left nothing latent declares substance ` +
					`"genesis-complete" and names neither`)
		}
	default:
		return fmt.Errorf(
			`materialization substance %q is undeclared; a world whose creation left `+
				`nothing latent declares "genesis-complete", and a world with a `+
				`frontier omits the word`, d.Substance)
	}
	regions := make([]RegionID, 0, len(d.Regions))
	for _, region := range d.Regions {
		regions = append(regions, region.RegionID)
		if err := region.Sanctify(); err != nil {
			return err
		}
	}
	if err := sanctifyUnique("region_id", regions); err != nil {
		return err
	}
	for _, refinement := range d.Refinements {
		if err := refinement.Sanctify(); err != nil {
			return err
		}
		if !contains(regions, refinement.RegionID) {
			return fmt.Errorf("refinement references unknown region %q", refinement.RegionID)
		}
	}
	return d.TemporaryState.Sanctify()
}

func (r Realm) declaredCovenantAbsences() []string {
	absences := make([]string, 0, 4)
	if !r.Observation.MemoryPolicy.Remembers() {
		absences = append(absences, `observation.memory_policy.mode "`+MemoryModeNone+`"`)
	}
	if r.Dynamics.DeclaresNoChance() {
		absences = append(absences, `dynamics.chance "`+ChanceNone+`"`)
	}
	if r.Lifecycle.DeclaresNoTerminal() {
		absences = append(absences, `lifecycle.terminal "`+TerminalNone+`"`)
	}
	if r.Materialization.DeclaresGenesisComplete() {
		absences = append(absences, `materialization.substance "`+SubstanceGenesisComplete+`"`)
	}
	return absences
}

func (r Realm) declaredVacantAbsences() []string {
	absences := make([]string, 0, 2)
	if r.Observation.DeclaresNoGaze() {
		absences = append(absences, `observation.gaze "`+GazeNone+`"`)
	}
	if r.Boundary.DeclaresNoEntry() {
		absences = append(absences, `boundary.entry "`+EntryNone+`"`)
	}
	return absences
}

// sanctifyTypedAbsence enforces the two laws that a typed absence must obey
// across classes: the declared protocol must carry the vocabulary at all, and
// no other class may promise what the absent class cannot supply. A
// permission that survives its subject is parsed-but-inert, which this
// covenant refuses more firmly than it refuses an unsupported feature.
func (r Realm) sanctifyTypedAbsence() error {
	version := r.Identity.ProtocolVersion
	vacant := r.declaredVacantAbsences()
	if len(vacant) != 0 && !ProtocolVersionAdmitsVacancy(version) {
		return fmt.Errorf(
			"identity: protocol %q carries no gaze or entry absence, yet this aion declares %s; "+
				"an aion that speaks those words declares protocol %q",
			version, strings.Join(vacant, " and "), ProtocolVersionVacancy)
	}
	covenant := r.declaredCovenantAbsences()
	if len(covenant) != 0 && !ProtocolVersionAdmitsAbsence(version) {
		return fmt.Errorf(
			"identity: protocol %q carries no typed absence, yet this aion declares %s; "+
				"an aion that speaks a typed absence declares protocol %q",
			version, strings.Join(covenant, " and "), ProtocolVersionAbsence)
	}

	if !r.Observation.MemoryPolicy.Remembers() {
		if r.Boundary.Export.MemoryMode == MemoryModeEncodedExperience {
			return errors.New(
				`boundary: export memory mode "encoded-experience" has no memory to carry in a ` +
					`world whose observation declares mode "none"; such a world exports memory mode "none"`)
		}
		if r.Boundary.Admission.MemoryMode == MemoryAdmit {
			return errors.New(
				`boundary: admission memory mode "admit" would continue a memory lineage into a ` +
					`world whose observation declares mode "none"; such a world admits with "seal" or "reject"`)
		}
		for _, outcome := range r.Lifecycle.Outcomes {
			if outcome.MemoryPolicy == MemoryModeEncodedExperience {
				return fmt.Errorf(
					`lifecycle: outcome %q keeps memory as "encoded-experience" in a world whose `+
						`observation declares mode "none"; such an outcome keeps memory as "none"`,
					outcome.OutcomeID)
			}
		}
	}

	if r.Dynamics.DeclaresNoChance() {
		// Every region draws its detail from a named stream, so a world that
		// leaves nothing to chance can hold no frontier. The class rites would
		// refuse this too, but for the region's missing stream rather than for
		// the choice that made it impossible.
		if len(r.Materialization.Regions) != 0 || len(r.Materialization.Refinements) != 0 {
			return errors.New(
				`materialization: a latent frontier generates detail from an entropy stream in a ` +
					`world that declares chance "none"; such a world declares substance ` +
					`"genesis-complete" and names no region`)
		}
		for _, law := range r.Laws.Laws {
			// The runtime decides what a prayer draws from this one
			// derivation; the refusal must read the same surface, or a world
			// could be admitted drawing from a stream it never declared.
			drawn, err := lawEntropyStreams(law)
			if err != nil {
				// A malformed indirect source is reference binding's refusal
				// to name, not this one's.
				continue
			}
			if streams := sortedStreamIDs(drawn); len(streams) != 0 {
				return fmt.Errorf(
					`laws: law %q draws from entropy stream %q in a world that declares `+
						`chance "none"; a law that draws belongs to a world that names its streams`,
					law.LawID, streams[0])
			}
		}
	}

	if r.Lifecycle.DeclaresNoTerminal() {
		if len(r.Boundary.Export.AllowedArtifacts) != 0 || len(r.Boundary.Export.AllowedCapabilities) != 0 {
			return errors.New(
				`boundary: export allows artifacts or capabilities in a world that declares ` +
					`terminal "none"; nothing leaves a world that never reaches an exit, so such ` +
					`a world allows neither`)
		}
	}
	return nil
}

// sortedStreamIDs orders a stream set so a refusal names the same stream on
// every run.
func sortedStreamIDs(streams map[StreamID]struct{}) []StreamID {
	ordered := make([]StreamID, 0, len(streams))
	for stream := range streams {
		ordered = append(ordered, stream)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	return ordered
}

// PastIdentity is one named identity in a world's declared past. The name is
// the identity. No other field is admitted: a number placed beside the name
// is not an identity, and must not enter the bytes a later birth will bind.
type PastIdentity struct {
	Name string `json:"name"`
}

// Sanctify admits only a canonical identifier. The charset is the one every
// other name in this package already uses; a second alphabet is not opened.
func (identity PastIdentity) Sanctify() error {
	return sanctifyName("past identity", identity.Name)
}

// Past is an optional sealed list of named identities. Omission and an empty
// list are the same canonical bytes and mean no declared past; they never
// mean the installed Realm clock.
type Past []PastIdentity

// Sanctify refuses a list of identities that is not a list of identities:
// an empty name, a name outside the canonical charset, or a repeated name.
// An empty list is not a refusal; it is no declared past.
func (past Past) Sanctify() error {
	names := make([]string, 0, len(past))
	for _, identity := range past {
		if err := identity.Sanctify(); err != nil {
			return err
		}
		names = append(names, identity.Name)
	}
	return sanctifyUnique("past identity", names)
}

// Realm is rejected unless all twelve declarations stand together. A world
// may also declare an optional sealed past of named identities; that field
// is not a thirteenth class. Omission and an empty list are the same bytes
// and mean no declared past.
type Realm struct {
	Identity        IdentityDeclaration  `json:"identity"`
	Genesis         GenesisDeclaration   `json:"genesis"`
	Ontology        OntologyDeclaration  `json:"ontology"`
	Space           SpaceDeclaration     `json:"space"`
	Verbs           VerbsDeclaration     `json:"verbs"`
	Laws            LawsDeclaration      `json:"laws"`
	Time            TimeDeclaration      `json:"time"`
	Dynamics        DynamicsDeclaration  `json:"dynamics"`
	Observation     GazeDeclaration      `json:"observation"`
	Lifecycle       DestinyDeclaration   `json:"lifecycle"`
	Boundary        ThresholdDeclaration `json:"boundary"`
	Materialization SubstanceDeclaration `json:"materialization"`
	Past            Past                 `json:"past,omitempty"`
}

// Sanctify binds all twelve answers, the optional declared past, and every
// cross-class reference. The past is not a thirteenth class; it is refused
// when its names do not hold, and an empty past is no declared past.
func (r Realm) Sanctify(installed ...[]string) error {
	set, err := installedRulebooksArg(installed)
	if err != nil {
		return err
	}
	// The context this entry point already carried: the supplied membership
	// set, and no bound reader. A world requiring a Host-supplied meaning is
	// refused here rather than admitted with that meaning unjudged.
	admitted, err := NewValueContext(set)
	if err != nil {
		return err
	}
	return r.SanctifyIn(admitted)
}

// SanctifyIn binds all twelve answers in one bound value context. Every class
// that judges a kind or a value receives that same context, so declaration,
// default, initial fact and argument cannot be answered by four different
// readings of what this world may hold.
func (r Realm) SanctifyIn(admitted ValueContext) error {
	if r.Observation.GenesisDelivery != "" && !ProtocolVersionAdmitsGenesisDelivery(r.Identity.ProtocolVersion) {
		return fmt.Errorf("observation.genesis_delivery requires protocol %s", ProtocolVersionGenesisDelivery)
	}
	if err := admitted.requireDeclaredReaders(r.Identity.declaredValues(), r.Identity.Rulebook); err != nil {
		return err
	}
	installed := [][]string{admitted.Installed()}
	classes := []struct {
		name string
		rite func() error
	}{
		{"identity", func() error { return r.Identity.Sanctify(installed...) }},
		{"genesis", r.Genesis.Sanctify},
		{"ontology", func() error { return r.Ontology.SanctifyIn(r.Identity.Rulebook, admitted) }},
		{"space", r.Space.Sanctify},
		{"verbs", func() error { return r.Verbs.SanctifyIn(r.Identity.Rulebook, admitted) }},
		{"laws", r.Laws.Sanctify},
		{"time", func() error { return r.Time.SanctifyIn(r.Identity.ProtocolVersion, r.Identity.Rulebook, admitted) }},
		{"dynamics", r.Dynamics.Sanctify},
		{"observation", r.Observation.Sanctify},
		{"lifecycle", r.Lifecycle.Sanctify},
		{"boundary", r.Boundary.Sanctify},
		{"materialization", r.Materialization.Sanctify},
	}
	for _, class := range classes {
		if err := class.rite(); err != nil {
			return fmt.Errorf("%s: %w", class.name, err)
		}
	}
	if err := r.Past.Sanctify(); err != nil {
		return fmt.Errorf("past: %w", err)
	}
	if err := r.sanctifyGenesisEntry(); err != nil {
		return err
	}
	if err := r.sanctifyTypedAbsence(); err != nil {
		return err
	}
	locations := make([]LocationID, 0, len(r.Space.Locations))
	for _, location := range r.Space.Locations {
		locations = append(locations, location.LocationID)
	}
	for _, anchor := range r.Genesis.EntranceAnchors {
		if !contains(locations, anchor) {
			return fmt.Errorf("entrance anchor %q is not a location", anchor)
		}
	}
	components := make([]ComponentID, 0, len(r.Ontology.Components))
	componentForms := make(map[ComponentID]ComponentDeclaration, len(r.Ontology.Components))
	archetypes := make([]ArchetypeID, 0, len(r.Ontology.Archetypes))
	archetypeForms := make(map[ArchetypeID]ArchetypeDeclaration, len(r.Ontology.Archetypes))
	for _, component := range r.Ontology.Components {
		components = append(components, component.ComponentID)
		componentForms[component.ComponentID] = component
	}
	for _, archetype := range r.Ontology.Archetypes {
		archetypes = append(archetypes, archetype.ArchetypeID)
		archetypeForms[archetype.ArchetypeID] = archetype
	}
	for _, entity := range r.Genesis.InitialEntities {
		if !contains(locations, entity.Location) || !contains(archetypes, entity.Archetype) {
			return fmt.Errorf("initial entity %q has unresolved location or archetype", entity.EntityID)
		}
		for _, required := range archetypeForms[entity.Archetype].Required {
			if _, exists := entity.Components[required]; !exists {
				return fmt.Errorf("initial entity %q lacks required component %q", entity.EntityID, required)
			}
		}
		componentNames := make([]ComponentID, 0, len(entity.Components))
		for component := range entity.Components {
			componentNames = append(componentNames, component)
		}
		for _, componentName := range sortedStrings(componentNames) {
			component := ComponentID(componentName)
			form, exists := componentForms[component]
			if !exists {
				return fmt.Errorf("initial entity %q has unknown component %q", entity.EntityID, component)
			}
			if err := form.SanctifyValueIn(
				entity.Components[component], r.Identity.Rulebook, admitted); err != nil {
				return fmt.Errorf("initial entity %q component %q: %w", entity.EntityID, component, err)
			}
		}
	}
	verbs := make([]VerbID, 0, len(r.Verbs.Verbs))
	laws := make([]LawID, 0, len(r.Laws.Laws))
	verbForms := make(map[VerbID]VerbDeclaration, len(r.Verbs.Verbs))
	lawForms := make(map[LawID]LawDeclaration, len(r.Laws.Laws))
	for _, verb := range r.Verbs.Verbs {
		verbs = append(verbs, verb.VerbID)
		verbForms[verb.VerbID] = verb
	}
	for _, law := range r.Laws.Laws {
		laws = append(laws, law.LawID)
		lawForms[law.LawID] = law
	}
	for _, verb := range r.Verbs.Verbs {
		law, exists := lawForms[verb.GoverningLaw]
		if !exists {
			return fmt.Errorf("verb %q has unknown law %q", verb.VerbID, verb.GoverningLaw)
		}
		if !contains(law.Governs, verb.VerbID) {
			return fmt.Errorf("verb %q and law %q are not reciprocally bound", verb.VerbID, verb.GoverningLaw)
		}
	}
	for _, edge := range r.Space.Edges {
		if !contains(verbs, edge.Verb) {
			return fmt.Errorf("space edge references unknown verb %q", edge.Verb)
		}
	}
	for _, law := range r.Laws.Laws {
		for _, verb := range law.Governs {
			form, exists := verbForms[verb]
			if !exists {
				return fmt.Errorf("law %q governs unknown verb %q", law.LawID, verb)
			}
			if form.GoverningLaw != law.LawID {
				return fmt.Errorf("law %q conflicts with verb %q governing law", law.LawID, verb)
			}
		}
	}
	for _, driver := range r.Dynamics.Drivers {
		verb, exists := verbForms[driver.Emits]
		if !exists {
			return fmt.Errorf("driver %q emits unknown verb %q", driver.DriverID, driver.Emits)
		}
		if !contains(verb.Origins, driver.Origin) {
			return fmt.Errorf("driver %q uses origin forbidden by verb %q", driver.DriverID, driver.Emits)
		}
	}
	for _, transition := range r.Lifecycle.Transitions {
		if !contains(laws, transition.Law) {
			return fmt.Errorf("life transition references unknown law %q", transition.Law)
		}
	}
	for _, epoch := range r.Time.LawEpochs {
		lawIDs := make([]LawID, 0, len(epoch.LawVersions))
		for law := range epoch.LawVersions {
			lawIDs = append(lawIDs, law)
		}
		for _, lawName := range sortedStrings(lawIDs) {
			law := LawID(lawName)
			version := epoch.LawVersions[law]
			form, exists := lawForms[law]
			if !exists || version == "" {
				return fmt.Errorf("law epoch references unknown or unversioned law %q", law)
			}
			if version != form.Version {
				return fmt.Errorf("law epoch version %q for %q differs from declaration %q", version, law, form.Version)
			}
		}
	}
	profiles := make([]ProfileID, 0, len(r.Observation.Profiles))
	for _, profile := range r.Observation.Profiles {
		profiles = append(profiles, profile.ProfileID)
	}
	entityNames := make(map[string]struct{}, len(r.Genesis.InitialEntities))
	for _, entity := range r.Genesis.InitialEntities {
		entityNames[string(entity.EntityID)] = struct{}{}
	}
	// Declared residents are genesis standings. Reference binding proves their
	// bodies and profiles exist without invoking boundary admission.
	for _, resident := range r.Genesis.Residents {
		if _, exists := entityNames[string(resident.EntityID)]; !exists {
			return fmt.Errorf("declared resident %q uses unknown entity %q", resident.SelfID, resident.EntityID)
		}
		if !contains(profiles, resident.ProfileID) {
			return fmt.Errorf("declared resident %q uses unknown profile %q", resident.SelfID, resident.ProfileID)
		}
	}
	if !r.Boundary.DeclaresNoEntry() {
		if !contains(archetypes, r.Boundary.Admission.DestinationArchetype) ||
			!contains(profiles, r.Boundary.Admission.DestinationProfile) ||
			!contains(locations, r.Boundary.Admission.EntranceAnchor) {
			return errors.New("admission references unknown archetype, profile, or entrance")
		}
	}
	capabilities := make([]CapabilityID, 0, len(r.Verbs.Verbs))
	for _, verb := range r.Verbs.Verbs {
		if !contains(capabilities, verb.Capability) {
			capabilities = append(capabilities, verb.Capability)
		}
	}
	for _, capability := range r.Boundary.Admission.AllowedCapabilities {
		if !contains(capabilities, capability) {
			return fmt.Errorf("admission allows undeclared capability %q", capability)
		}
	}
	for _, capability := range r.Boundary.Export.AllowedCapabilities {
		if !contains(capabilities, capability) {
			return fmt.Errorf("export allows undeclared capability %q", capability)
		}
	}
	for _, artifact := range r.Boundary.Export.AllowedArtifacts {
		if _, exists := entityNames[string(artifact)]; !exists {
			return fmt.Errorf("export allows unknown artifact %q", artifact)
		}
	}
	streams := make([]StreamID, 0, len(r.Dynamics.EntropyStreams))
	for _, stream := range r.Dynamics.EntropyStreams {
		streams = append(streams, stream.StreamID)
	}
	for _, region := range r.Materialization.Regions {
		if !contains(streams, region.EntropyStream) {
			return fmt.Errorf("region %q uses unknown entropy stream %q", region.RegionID, region.EntropyStream)
		}
		if region.CatchUpLaw != nil && !contains(laws, *region.CatchUpLaw) {
			return fmt.Errorf("region %q uses unknown catch-up law %q", region.RegionID, *region.CatchUpLaw)
		}
	}
	return nil
}

// sanctifyGenesisEntry refuses a named beginning that the declared past
// does not hold. An omitted name is not this door: a declared past with
// no beginning is still scripture, and genesis refuses to carve it.
func (r Realm) sanctifyGenesisEntry() error {
	name := r.Genesis.BeginsAt
	if name == "" {
		return nil
	}
	for _, identity := range r.Past {
		if identity.Name == name {
			return nil
		}
	}
	if len(r.Past) == 0 {
		return fmt.Errorf("genesis begins at %q but the world declares no past", name)
	}
	return fmt.Errorf("genesis begins at %q, which is not a declared past identity", name)
}

// DeclaredGenesisEntry answers the past digest and the name the first light
// must carve. No declared past answers empty values. A declared past
// without a name, a name without a past, or a name the past does not
// hold, is refused.
func (r Realm) DeclaredGenesisEntry() (Hash, string, error) {
	if err := r.sanctifyGenesisEntry(); err != nil {
		return "", "", err
	}
	if len(r.Past) == 0 {
		return "", "", nil
	}
	if r.Genesis.BeginsAt == "" {
		return "", "", errors.New("a declared past requires genesis to begin at one of its names")
	}
	digest, err := CanonicalDigest(r.Past)
	if err != nil {
		return "", "", err
	}
	return digest, r.Genesis.BeginsAt, nil
}
