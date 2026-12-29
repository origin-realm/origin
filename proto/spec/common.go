// Package spec names the covenant between an aion and the ORIGIN runtime.
package spec

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// ProtocolVersion is the covenant in which every one of the twelve classes
// answers with present semantics. It carries no typed absence.
const ProtocolVersion = "0.1.0"

// ProtocolVersionAbsence adds typed absences for memory, chance, substance,
// and the terminal automaton. An aion that uses one needs this version or
// a later version that admits it. This version has no gaze or entry absence.
const ProtocolVersionAbsence = "0.1.1"

// ProtocolVersionVacancy is the covenant that adds two further typed
// absences: nothing watches, and nobody arrives. It includes every
// absence 0.1.1 already named. An aion that speaks gaze none or entry none
// declares this version. 0.1.1 is not silently widened.
const ProtocolVersionVacancy = "0.1.2"

// ProtocolVersionValues is the covenant that admits the optional values
// descriptor, through which a Host may supply the meaning of a kind this build
// does not compile. It includes every absence 0.1.2 already named. An aion that
// names value meanings declares this version. Inclusion is written out member
// by member below; nothing here is ordered, and no earlier version is silently
// widened by the existence of a later one.
const ProtocolVersionValues = "0.1.3"

// ProtocolVersionTimeValue adds an optional book-owned value to time while
// retaining the earlier capabilities as explicit members below.
const ProtocolVersionTimeValue = "0.1.4"

// ProtocolVersionGenesisDelivery admits explicit delivery to every declared resident.
const ProtocolVersionGenesisDelivery = "0.1.5"

// ProtocolVersionLifecycleGuardReads records every fact consulted by a
// lifecycle write guard. Earlier sealed worlds retain their original records.
const ProtocolVersionLifecycleGuardReads = "0.1.6"

const GenesisDeliveryAllDeclared = "all-declared"

// ProtocolVersionAdmitsGenesisDelivery is exact closed membership.
func ProtocolVersionAdmitsGenesisDelivery(declared string) bool {
	return declared == ProtocolVersionGenesisDelivery || declared == ProtocolVersionLifecycleGuardReads
}

// The typed absences. Each is a positive word in the class that owns it.
// An empty collection is never a declaration: omission, JSON null, and an
// untyped "none" fail closed in every supported version.
const (
	MemoryModeEncodedExperience = "encoded-experience"
	MemoryModeNone              = "none"
	ChanceNone                  = "none"
	SubstanceGenesisComplete    = "genesis-complete"
	TerminalNone                = "none"
	GazeNone                    = "none"
	EntryNone                   = "none"
)

// SupportedProtocolVersions is the exact closed set of interpreters this
// build carries. It is a set, never a range and never a negotiation: a
// version outside it is refused rather than approximated.
func SupportedProtocolVersions() []string {
	return []string{
		ProtocolVersion,
		ProtocolVersionAbsence,
		ProtocolVersionVacancy,
		ProtocolVersionValues,
		ProtocolVersionTimeValue,
		ProtocolVersionGenesisDelivery,
		ProtocolVersionLifecycleGuardReads,
	}
}

// SanctifyProtocolVersion is the single authority over which protocol this
// build speaks. Every gate that judges a declared version asks this one
// question, so no two gates can count the same closed set differently.
func SanctifyProtocolVersion(declared string) error {
	if declared == "" {
		return errors.New("protocol version is required")
	}
	if contains(SupportedProtocolVersions(), declared) {
		return nil
	}
	return fmt.Errorf("protocol version %q is unsupported; this runtime implements exactly %s",
		declared, strings.Join(SupportedProtocolVersions(), " and "))
}

// ProtocolVersionAdmitsAbsence reports whether a declared version carries
// the four original absence words: memory, chance, substance, and the
// terminal automaton. Protocol 0.1.0 admits none of these words.
func ProtocolVersionAdmitsAbsence(declared string) bool {
	return declared == ProtocolVersionAbsence ||
		declared == ProtocolVersionVacancy ||
		declared == ProtocolVersionValues ||
		declared == ProtocolVersionTimeValue || declared == ProtocolVersionGenesisDelivery ||
		declared == ProtocolVersionLifecycleGuardReads
}

// ProtocolVersionAdmitsVacancy reports whether a declared version carries
// gaze none and entry none. 0.1.2, 0.1.3 and 0.1.4 do; 0.1.1 is not widened.
func ProtocolVersionAdmitsVacancy(declared string) bool {
	return declared == ProtocolVersionVacancy || declared == ProtocolVersionValues ||
		declared == ProtocolVersionTimeValue || declared == ProtocolVersionGenesisDelivery ||
		declared == ProtocolVersionLifecycleGuardReads
}

// ProtocolVersionAdmitsValueReaders reports whether a declared version carries
// the optional values descriptor. 0.1.3 and 0.1.4 do. An earlier version refuses
// that descriptor, including a null or empty spelling: the accepted meanings of
// a version already written are not widened by a version written after it.
func ProtocolVersionAdmitsValueReaders(declared string) bool {
	return declared == ProtocolVersionValues || declared == ProtocolVersionTimeValue ||
		declared == ProtocolVersionGenesisDelivery || declared == ProtocolVersionLifecycleGuardReads
}

// ProtocolVersionAdmitsTimeBookValue is deliberately not a version comparison.
func ProtocolVersionAdmitsTimeBookValue(declared string) bool {
	return declared == ProtocolVersionTimeValue || declared == ProtocolVersionGenesisDelivery ||
		declared == ProtocolVersionLifecycleGuardReads
}

// RulebookRealm is the name of the rulebook this build carries as its floor:
// Realm 0.1, the twelve declaration classes.
const RulebookRealm = "origin-realm"

// RulebookTerra is the second rulebook whose quantity meaning this build can
// execute. It is admitted only when a Host offers it; production knowledge of
// its meaning does not add it to the compiled floor.
const RulebookTerra = "origin-terra"

// InstalledRulebooks is the exact compiled floor every Host holds. Summoning
// joins explicit Host offers to this floor, and SanctifyRulebook judges only
// the supplied set. Each set is closed: a name outside it is refused rather
// than approximated.
func InstalledRulebooks() []string {
	return []string{RulebookRealm}
}

// SanctifyRulebook is the single authority over which rulebook a site holds.
// Every gate that judges a declared rulebook asks this one question, and the
// set it counts is the set that site supplies. The compiled list is not
// consulted here; a caller that means the floor this build carries must pass
// InstalledRulebooks explicitly.
//
// The field is a door, not a label. These are the conditions, and every
// unmet one refuses; none is skipped silently:
//
//  1. "" is accepted and means the installed Realm version set {0.1.0, 0.1.1, 0.1.2}
//     — the same as an omitted key, because the canonical form cannot tell
//     them apart and the covenant's other optional discriminators already
//     read a blank word as omission. This answer does not consult the set.
//  2. A name the supplied set holds is accepted exactly as written, and
//     writing it changes the canonical seal. The exact name "origin-realm"
//     is a member of the floor this build carries.
//  3. Any other name is refused by that name — no case folding, no trimming,
//     no approximation of a name that merely resembles one the set holds.
//  4. A nil set is not the compiled list. A present name then cannot be
//     judged, and the refusal says so rather than answering from a default.
func SanctifyRulebook(declared string, installed []string) error {
	if declared == "" {
		return nil
	}
	if installed == nil {
		return fmt.Errorf("rulebook %q: membership cannot be judged: no installed set was supplied", declared)
	}
	if contains(installed, declared) {
		return nil
	}
	held := strings.Join(installed, " and ")
	if held == "" {
		return fmt.Errorf("rulebook %q is unknown and will not be trusted; this runtime holds no rulebook", declared)
	}
	return fmt.Errorf("rulebook %q is unknown and will not be trusted; this runtime holds exactly %s",
		declared, held)
}

// installedRulebooksArg reads the one set a variadic site was given.
// Omitting the argument yields a nil set, which is absence, not a default.
func installedRulebooksArg(supplied [][]string) ([]string, error) {
	switch len(supplied) {
	case 0:
		return nil, nil
	case 1:
		return supplied[0], nil
	default:
		return nil, errors.New("at most one installed rulebook set may be supplied")
	}
}

// Names remain opaque across aions and acquire meaning only through lineage.
type (
	RealmID         string
	RunID           string
	SelfID          string
	ContinuityRoot  string
	IncarnationID   string
	MindEpochID     string
	LeaseID         string
	EventID         string
	PrayerID        string
	LocationID      string
	EntityID        string
	ComponentID     string
	ArchetypeID     string
	VerbID          string
	LawID           string
	DriverID        string
	OutcomeID       string
	CapabilityID    string
	ArtifactID      string
	BodyID          string
	RegionID        string
	ProfileID       string
	StreamID        string
	ChronostratumID string
	RegimeID        string
	LawEpochID      string
	WorldMoment     uint64
	LedgerPosition  uint64
)

// Hash names a lower-case SHA-256 commitment.
type Hash string

// DeclarationMark separates executable scripture from human inscription.
type DeclarationMark struct {
	Semantic bool `json:"semantic"`
	Metadata bool `json:"metadata"`
}

// Sanctify rejects declarations whose authority is ambiguous.
func (m DeclarationMark) Sanctify() error {
	if m.Semantic == m.Metadata {
		return errors.New("exactly one of semantic or metadata must be true")
	}
	return nil
}

// Clause is the closed, recursively typed condition language of v0.1.
type Clause struct {
	Op    string          `json:"op"`
	Path  string          `json:"path,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
	Args  []Clause        `json:"args,omitempty"`
}

// Sanctify admits only operators whose execution is defined by this covenant.
func (p Clause) Sanctify() error {
	switch p.Op {
	case "true", "false":
		if p.Path != "" || len(p.Value) != 0 || len(p.Args) != 0 {
			return fmt.Errorf("predicate %q accepts no operands", p.Op)
		}
	case "eq", "ne", "lt", "lte", "gt", "gte", "exists":
		if p.Path == "" {
			return fmt.Errorf("predicate %q requires path", p.Op)
		}
		if p.Op == "exists" {
			if len(p.Value) != 0 {
				return fmt.Errorf("predicate %q accepts no value", p.Op)
			}
		} else {
			if len(p.Value) == 0 {
				return fmt.Errorf("predicate %q requires value", p.Op)
			}
			if err := sanctifyRaw("predicate value", p.Value); err != nil {
				return err
			}
			if _, _, err := p.ComparedPath(); err != nil {
				return fmt.Errorf("predicate %q: %w", p.Op, err)
			}
		}
		if len(p.Args) != 0 {
			return fmt.Errorf("predicate %q does not accept args", p.Op)
		}
	case "and", "or":
		if len(p.Args) < 2 || p.Path != "" || len(p.Value) != 0 {
			return fmt.Errorf("predicate %q requires at least two args", p.Op)
		}
	case "not":
		if len(p.Args) != 1 || p.Path != "" || len(p.Value) != 0 {
			return errors.New("predicate not requires exactly one arg")
		}
	default:
		return fmt.Errorf("unknown predicate operator %q", p.Op)
	}
	for index := range p.Args {
		if err := p.Args[index].Sanctify(); err != nil {
			return fmt.Errorf("predicate arg %d: %w", index, err)
		}
	}
	return nil
}

// ComparedPath returns the authoritative path carried by a comparison
// value. Comparison objects carry exactly {"from":"<path>"}; any other object
// is refused so an inert expression cannot masquerade as executable law.
func (p Clause) ComparedPath() (string, bool, error) {
	switch p.Op {
	case "eq", "ne", "lt", "lte", "gt", "gte":
	default:
		return "", false, nil
	}

	trimmed := bytes.TrimSpace(p.Value)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false, nil
	}
	if err := rejectDuplicateKeys(trimmed); err != nil {
		return "", false, err
	}

	var carrier map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &carrier); err != nil {
		return "", false, fmt.Errorf("comparison value is not a readable object: %w", err)
	}
	raw, carries := carrier["from"]
	if !carries || len(carrier) != 1 {
		return "", false, errors.New(`a comparison object carries only "from"`)
	}

	var path string
	if err := json.Unmarshal(raw, &path); err != nil || path == "" {
		return "", false, errors.New(`comparison "from" must name a path as text`)
	}
	return path, true, nil
}

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,127}$`)
	semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?$`)
)

func sanctifyName(kind, value string) error {
	if !namePattern.MatchString(value) {
		return fmt.Errorf("%s %q is not a canonical name", kind, value)
	}
	return nil
}

func sanctifyVersion(kind, value string) error {
	if !semverPattern.MatchString(value) {
		return fmt.Errorf("%s %q is not semantic version text", kind, value)
	}
	return nil
}

func sanctifyHash(kind string, value Hash) error {
	text, ok := strings.CutPrefix(string(value), "sha256:")
	if !ok {
		return fmt.Errorf("%s must carry a sha256: prefix", kind)
	}
	if len(text) != 64 {
		return fmt.Errorf("%s must contain 32-byte SHA-256", kind)
	}
	decoded, err := hex.DecodeString(text)
	if err != nil || len(decoded) != 32 || text != strings.ToLower(text) {
		return fmt.Errorf("%s must be lower-case SHA-256", kind)
	}
	return nil
}

func sanctifyUnique[T ~string](kind string, values []T) error {
	seen := make(map[T]struct{}, len(values))
	for _, value := range values {
		if err := sanctifyName(kind, string(value)); err != nil {
			return err
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("duplicate %s %q", kind, value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func sanctifyRaw(kind string, value json.RawMessage) error {
	if len(value) == 0 || !json.Valid(value) {
		return fmt.Errorf("%s must be valid JSON", kind)
	}
	return nil
}

func contains[T comparable](values []T, sought T) bool {
	for _, value := range values {
		if value == sought {
			return true
		}
	}
	return false
}

// DecodeRealm summons exactly one realm and rejects undeclared inscriptions.
//
// The optional set is the members membership is counted against. Omitting it
// is not a default to the list this build compiled: a present name then
// stops being judged rather than being answered from that list.
func DecodeRealm(scripture []byte, installed ...[]string) (*Realm, error) {
	set, err := installedRulebooksArg(installed)
	if err != nil {
		return nil, err
	}
	// The context this caller already carries is its membership set and no
	// reader at all. That is not a permissive default: it answers exactly what
	// this entry point answered before the values opening existed, and it
	// refuses a package that requires a meaning nobody supplied.
	admitted, err := NewValueContext(set)
	if err != nil {
		return nil, err
	}
	return DecodeRealmIn(scripture, admitted)
}

// DecodeRealmIn summons exactly one realm in one bound value context. The
// context supplies both the membership set and every Host-offered value
// meaning; a package that requires a meaning the context does not bind is
// refused rather than decoded into an unjudged value.
func DecodeRealmIn(scripture []byte, admitted ValueContext) (*Realm, error) {
	if !utf8.Valid(scripture) {
		return nil, errors.New("decode aion: scripture is not valid UTF-8")
	}
	if err := refuseJSONLoneSurrogates(scripture); err != nil {
		return nil, errors.New("decode aion: scripture is not a sequence of Unicode scalar values")
	}
	if err := rejectInexactKeys(scripture, reflect.TypeOf(Realm{}), "aion"); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(scripture))
	decoder.DisallowUnknownFields()
	var aion Realm
	if err := decoder.Decode(&aion); err != nil {
		return nil, fmt.Errorf("decode aion: %w", err)
	}
	if err := rejectDuplicateKeys(scripture); err != nil {
		return nil, err
	}
	if err := rejectTrailingJSON(decoder); err != nil {
		return nil, err
	}
	if err := requireEntropyStreamParameters(scripture); err != nil {
		return nil, err
	}
	// Consult the original bytes so decoding into a pointer cannot turn null
	// into omission. No value of an added kind has been judged yet.
	requirement, err := readValueRequirement(scripture)
	if err != nil {
		return nil, err
	}
	if err := admitted.requireDeclaredReaders(requirement.Values, requirement.Rulebook); err != nil {
		return nil, err
	}
	// The decoded declaration must name exactly the meanings the raw gate read.
	if err := aion.Identity.requireDeclaredValuesMatch(requirement.Values); err != nil {
		return nil, err
	}
	if err := requireGenesisDeliveryPresence(scripture, aion.Identity.ProtocolVersion); err != nil {
		return nil, err
	}
	if err := aion.SanctifyIn(admitted); err != nil {
		return nil, err
	}
	if aion.Time.BookValue != nil {
		owned, err := CanonicalBytes(aion.Time.BookValue.Value)
		if err != nil {
			return nil, fmt.Errorf("time.book_value: %w", err)
		}
		aion.Time.BookValue.Value = append(json.RawMessage(nil), owned...)
	}
	return &aion, nil
}

// requireEntropyStreamParameters refuses a range that arose from Go zero
// values rather than scripture. Both endpoints are mandatory even when the
// declared range is zero through zero.
func requireEntropyStreamParameters(scripture []byte) error {
	var aion struct {
		Dynamics struct {
			EntropyStreams []map[string]json.RawMessage `json:"entropy_streams"`
		} `json:"dynamics"`
	}
	if err := json.Unmarshal(scripture, &aion); err != nil {
		return fmt.Errorf("decode aion: %w", err)
	}
	for index, stream := range aion.Dynamics.EntropyStreams {
		for _, field := range []string{"domain", "distribution", "minimum", "maximum"} {
			value, declared := stream[field]
			if !declared {
				return fmt.Errorf("decode aion: dynamics.entropy_streams[%d] lacks required field %q", index, field)
			}
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return fmt.Errorf("decode aion: dynamics.entropy_streams[%d] has null required field %q", index, field)
			}
		}
	}
	return nil
}

// rejectInexactKeys closes encoding/json's case-folded field aliases.
func rejectInexactKeys(scripture []byte, form reflect.Type, path string) error {
	var value json.RawMessage
	if err := json.Unmarshal(scripture, &value); err != nil {
		return fmt.Errorf("decode aion: %w", err)
	}
	return walkExactKeys(value, form, path, make(map[reflect.Type]map[string]reflect.Type))
}

func walkExactKeys(scripture json.RawMessage, form reflect.Type, path string, fieldsByType map[reflect.Type]map[string]reflect.Type) error {
	for form.Kind() == reflect.Pointer {
		form = form.Elem()
	}
	if form == reflect.TypeOf(json.RawMessage{}) {
		return nil
	}

	switch form.Kind() {
	case reflect.Struct:
		var object map[string]json.RawMessage
		if err := json.Unmarshal(scripture, &object); err != nil {
			return nil
		}
		fields, cached := fieldsByType[form]
		if !cached {
			fields = exactJSONFields(form)
			fieldsByType[form] = fields
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			raw := object[key]
			field, known := fields[key]
			if !known {
				return fmt.Errorf("decode aion: %s contains %q, which is not an exact JSON field", path, key)
			}
			if err := walkExactKeys(raw, field, path+"."+key, fieldsByType); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		var values []json.RawMessage
		if err := json.Unmarshal(scripture, &values); err != nil {
			return nil
		}
		for index, value := range values {
			if err := walkExactKeys(value, form.Elem(), fmt.Sprintf("%s[%d]", path, index), fieldsByType); err != nil {
				return err
			}
		}
	case reflect.Map:
		var values map[string]json.RawMessage
		if err := json.Unmarshal(scripture, &values); err != nil {
			return nil
		}
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := values[key]
			if err := walkExactKeys(value, form.Elem(), path+"."+key, fieldsByType); err != nil {
				return err
			}
		}
	}
	return nil
}

func exactJSONFields(form reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type)
	for index := 0; index < form.NumField(); index++ {
		field := form.Field(index)
		if field.PkgPath != "" {
			continue
		}
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if name == "" && field.Anonymous {
			for embeddedName, embeddedForm := range exactJSONFields(field.Type) {
				fields[embeddedName] = embeddedForm
			}
			continue
		}
		if name == "" {
			name = field.Name
		}
		fields[name] = field.Type
	}
	return fields
}

// rejectDuplicateKeys rejects an object key repeated within the same object.
func rejectDuplicateKeys(scripture []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(scripture))
	token, err := decoder.Token()
	if err != nil {
		if err == io.EOF {
			return nil
		}
		return fmt.Errorf("decode aion: %w", err)
	}
	if err := walkDuplicateKeys(decoder, token); err != nil {
		return err
	}
	return nil
}

func walkDuplicateKeys(decoder *json.Decoder, token json.Token) error {
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			if _, duplicated := seen[name]; duplicated {
				return fmt.Errorf("aion contains duplicate object key %q", name)
			}
			seen[name] = struct{}{}
			value, err := decoder.Token()
			if err != nil {
				return err
			}
			if err := walkDuplicateKeys(decoder, value); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			value, err := decoder.Token()
			if err != nil {
				return err
			}
			if err := walkDuplicateKeys(decoder, value); err != nil {
				return err
			}
		}
	}
	_, err := decoder.Token()
	return err
}

func rejectTrailingJSON(decoder *json.Decoder) error {
	var trailing json.RawMessage
	err := decoder.Decode(&trailing)
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return fmt.Errorf("decode trailing aion data: %w", err)
	}
	return errors.New("aion contains more than one JSON value")
}

func sortedStrings[T ~string](values []T) []string {
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = string(value)
	}
	sort.Strings(result)
	return result
}

// requireGenesisDeliveryPresence preserves the distinction between omission and null.
func requireGenesisDeliveryPresence(scripture []byte, version string) error {
	var raw struct {
		Observation map[string]json.RawMessage `json:"observation"`
	}
	if err := json.Unmarshal(scripture, &raw); err != nil {
		return err
	}
	value, present := raw.Observation["genesis_delivery"]
	if !present {
		return nil
	}
	if !ProtocolVersionAdmitsGenesisDelivery(version) {
		return fmt.Errorf("observation.genesis_delivery requires protocol %s", ProtocolVersionGenesisDelivery)
	}
	var policy string
	if err := json.Unmarshal(value, &policy); err != nil || policy != GenesisDeliveryAllDeclared {
		return errors.New("observation.genesis_delivery must be the string all-declared")
	}
	return nil
}
