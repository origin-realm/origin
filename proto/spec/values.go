package spec

// A Host may bind trusted readers without changing canonical ownership.
// A reader sees detached canonical JSON and returns only admission or refusal.
// The immutable context joins installed books and reader contracts; no process
// registry or caller-maintained kind list supplies another source of authority.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
)

// isJSONNull reports whether raw content is the JSON null literal. Several
// gates ask this, because encoding/json reads null into a typed zero and
// reports no error, which would let an absent value pass as a present one.
func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// ValuesABIOwnedCanonicalJSON is the single member of the closed representation
// ABI set. Every other spelling is refused. The suffix promises no negotiation,
// no future member, and no migration policy; a second representation would be a
// second decision, taken then and not implied now.
const ValuesABIOwnedCanonicalJSON = "owned-canonical-json/1"

// ErrHostValueReader marks a failure inside a Host-supplied value reader: a
// panic, or an internally missing callable. An offered nil callable is refused
// at construction. Ordinary value refusals do not carry this sentinel.
var ErrHostValueReader = errors.New("spec: host value reader failed")

// ValueReader accepts or refuses one value. Its argument is a detached copy of
// the canonical JSON the core has already rendered and will store; writing
// through it changes nothing that is true. A reader returns an error to refuse
// and nil to accept, and it returns nothing else — there is no channel here for
// a replacement value, a normalisation, or a recovery.
type ValueReader func(detachedCanonicalJSON json.RawMessage) error

// ValueReaderContract is one author-stated value meaning, named identically by
// the package and by the Host that offers it.
//
// ContractDigest is the author's own digest of its own semantic-contract
// artifact. This build validates the spelling and the exact equality between
// package and Host, and does nothing else with it: it never fetches the
// artifact, never recomputes that digest, and never verifies that the artifact
// describes what the callable does. It is distinct from the structural seal
// this package computes over the descriptor. Neither hash proves executable
// identity, scientific truth, or semantic equivalence.
type ValueReaderContract struct {
	Kind           ValueKind `json:"kind"`
	Implementation string    `json:"implementation"`
	Version        string    `json:"version"`
	ContractDigest Hash      `json:"contract_digest"`
}

// Sanctify admits one contract for form. The kind must be a name this covenant
// can spell and must not override a floor kind. The book-specific gate also
// refuses overriding meanings already compiled for that same book.
func (contract ValueReaderContract) Sanctify() error {
	if err := sanctifyName("values reader kind", string(contract.Kind)); err != nil {
		return err
	}
	if isFloorKind(contract.Kind) {
		return fmt.Errorf("values reader kind %q is a floor kind, which no book may override",
			contract.Kind)
	}
	if err := sanctifyName("values reader implementation", contract.Implementation); err != nil {
		return err
	}
	if err := sanctifyVersion("values reader version", contract.Version); err != nil {
		return err
	}
	return sanctifyHash("values reader contract_digest", contract.ContractDigest)
}

// ValuesDescriptor is the optional sealed capability a package names inside its
// rulebook binding. Its Go field is a pointer, so an unwritten descriptor
// vanishes from the sealed form and moves no seal a world already bears.
//
// A present descriptor is complete: the closed ABI, and at least one reader, in
// ascending kind order, with no duplicate and no unknown member. Absence means
// the old path, and a world without one keeps exactly the interpretation it had.
type ValuesDescriptor struct {
	ABI     string                `json:"abi"`
	Readers []ValueReaderContract `json:"readers"`
}

// Sanctify admits a present descriptor for form. A nil receiver is omission and
// costs nothing, exactly as an omitted rulebook binding does.
func (d *ValuesDescriptor) Sanctify(rulebook string) error {
	if d == nil {
		return nil
	}
	if rulebook == "" {
		return errors.New("rulebook_binding values names value meanings for no book")
	}
	if d.ABI != ValuesABIOwnedCanonicalJSON {
		return fmt.Errorf(
			"rulebook_binding values abi %q is unsupported; this runtime implements exactly %q",
			d.ABI, ValuesABIOwnedCanonicalJSON)
	}
	if len(d.Readers) == 0 {
		return errors.New("rulebook_binding values is present but names no reader")
	}
	seen := make(map[ValueKind]struct{}, len(d.Readers))
	for index, contract := range d.Readers {
		if err := contract.Sanctify(); err != nil {
			return fmt.Errorf("rulebook_binding values reader %d: %w", index, err)
		}
		if _, duplicate := seen[contract.Kind]; duplicate {
			return fmt.Errorf("rulebook_binding values names kind %q more than once", contract.Kind)
		}
		if contains(kindsAddedByBook[installedBookName(rulebook)], contract.Kind) {
			return fmt.Errorf("rulebook %q already installs kind %q", rulebook, contract.Kind)
		}
		seen[contract.Kind] = struct{}{}
		if index > 0 && d.Readers[index-1].Kind >= contract.Kind {
			return fmt.Errorf(
				"rulebook_binding values readers are not in ascending kind order at %q",
				contract.Kind)
		}
	}
	return nil
}

// sameValuesDescriptor reports whether two descriptors name exactly the same
// meanings. A binding matches exactly, including abi, kind, implementation,
// version and contract digest; an extra offered reader is not automatically
// compatible with an unchanged package.
func sameValuesDescriptor(left, right *ValuesDescriptor) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	if left.ABI != right.ABI || len(left.Readers) != len(right.Readers) {
		return false
	}
	for index := range left.Readers {
		if left.Readers[index] != right.Readers[index] {
			return false
		}
	}
	return true
}

// BoundValueReader is one book's stated contract paired with the callable that
// honours it. The pairing is the point: a contract without a callable is a
// claim, and a callable without a contract is an undisclosed meaning.
type BoundValueReader struct {
	Book     string
	Contract ValueReaderContract
	Read     ValueReader
}

type boundReader struct {
	contract ValueReaderContract
	read     ValueReader
}

// ValueContext is the one immutable context an admitted world is judged in. It
// holds the joined book-membership set and the resolved book-to-kind-to-reader
// mapping together, so the admitted added kinds and the available readers are
// one fact rather than two lists that can drift apart. Its reader keys define
// the kinds a reader adds; there is no separate caller-maintained kind list.
//
// The zero value is the compiled floor with no reader, which is exactly the
// context every entry point predating this opening already carried. It is
// therefore not a permissive default: it answers precisely what those callers
// answered before, and fails closed on any kind only a reader could supply.
//
// The context freezes the selected function identity. It does not freeze the
// mutable variables a Go closure may have captured, and it cannot.
type ValueContext struct {
	installed []string
	readers   map[string]map[ValueKind]boundReader
}

// NewValueContext freezes one membership set and one set of bound readers.
//
// This is the early gate, and it is the only place a callable enters. It runs
// before any value is admitted and before admitKind can reach its
// floor-kind short circuit, so a reader that would shadow a floor kind or a
// meaning this build already installs is refused here rather than silently
// losing to the compiled table later.
func NewValueContext(installed []string, bound ...BoundValueReader) (ValueContext, error) {
	context := ValueContext{installed: cloneInstalledSet(installed)}
	if len(bound) == 0 {
		return context, nil
	}
	context.readers = make(map[string]map[ValueKind]boundReader, len(bound))
	for _, offered := range bound {
		book := offered.Book
		if err := sanctifyName("values reader book", book); err != nil {
			return ValueContext{}, err
		}
		if !contains(context.installed, book) {
			return ValueContext{}, fmt.Errorf(
				"rulebook %q offers value meanings but is not a member of the installed set", book)
		}
		if err := offered.Contract.Sanctify(); err != nil {
			return ValueContext{}, fmt.Errorf("rulebook %q: %w", book, err)
		}
		if contains(kindsAddedByBook[book], offered.Contract.Kind) {
			return ValueContext{}, fmt.Errorf(
				"rulebook %q already installs kind %q in this build, which an offering may not override",
				book, offered.Contract.Kind)
		}
		if offered.Read == nil {
			return ValueContext{}, fmt.Errorf("rulebook %q offers kind %q without a callable reader",
				book, offered.Contract.Kind)
		}
		byKind, held := context.readers[book]
		if !held {
			byKind = make(map[ValueKind]boundReader, len(bound))
			context.readers[book] = byKind
		}
		if _, duplicate := byKind[offered.Contract.Kind]; duplicate {
			return ValueContext{}, fmt.Errorf("rulebook %q offers kind %q more than once",
				book, offered.Contract.Kind)
		}
		byKind[offered.Contract.Kind] = boundReader{contract: offered.Contract, read: offered.Read}
	}
	return context, nil
}

// Installed renders the membership set this context counts against. The result
// is a copy; a caller that appends to it does not widen an admitted world.
func (c ValueContext) Installed() []string { return cloneInstalledSet(c.installed) }

// Contracts renders one book's bound reader contracts in ascending kind order.
func (c ValueContext) Contracts(book string) []ValueReaderContract {
	byKind := c.readers[installedBookName(book)]
	contracts := make([]ValueReaderContract, 0, len(byKind))
	for _, bound := range byKind {
		contracts = append(contracts, bound.contract)
	}
	sort.Slice(contracts, func(i, j int) bool { return contracts[i].Kind < contracts[j].Kind })
	return contracts
}

// AddedKinds names every kind one book adds beyond the floor in this context:
// the kinds this build compiled for that book, and the kinds its bound readers
// supply. A compiled kind this machine cannot recover is refused by name, as it
// was before this opening.
func (c ValueContext) AddedKinds(book string) ([]ValueKind, error) {
	name := installedBookName(book)
	compiled := kindsAddedByBook[name]
	added := make([]ValueKind, 0, len(compiled)+len(c.readers[name]))
	for _, kind := range compiled {
		if _, recoverable := addedKindRecoverers[kind]; !recoverable {
			return nil, fmt.Errorf("rulebook %q adds kind %q which this machine cannot recover", name, kind)
		}
		added = append(added, kind)
	}
	for kind := range c.readers[name] {
		added = append(added, kind)
	}
	sort.Slice(added, func(i, j int) bool { return added[i] < added[j] })
	return added, nil
}

// admitKind answers whether one declared kind stands in this context.
func (c ValueContext) admitKind(kind ValueKind, book string) error {
	if isFloorKind(kind) {
		return nil
	}
	added, err := c.AddedKinds(book)
	if err != nil {
		return err
	}
	if contains(added, kind) {
		return nil
	}
	return fmt.Errorf("unknown component kind %q", kind)
}

// reader answers the callable bound to one book's added kind, if any.
func (c ValueContext) reader(kind ValueKind, book string) (boundReader, bool) {
	bound, held := c.readers[installedBookName(book)][kind]
	return bound, held
}

// sanctifyAddedKindValue judges a value whose kind is not on the floor. The
// compiled meanings answer first and are unchanged by this opening; a kind only
// a reader supplies reaches the reader through the one path below.
func (c ValueContext) sanctifyAddedKindValue(kind ValueKind, value json.RawMessage, book string) error {
	if err := c.admitKind(kind, book); err != nil {
		return err
	}
	if recoverer := addedKindRecoverers[kind]; recoverer != nil && contains(kindsAddedByBook[installedBookName(book)], kind) {
		// encoding/json unmarshals JSON null into the recoverer's typed zero
		// and reports no error; the component gate already refuses that input.
		if isJSONNull(value) {
			return fmt.Errorf("value is null, which is not a value of kind %q", kind)
		}
		return recoverer(kind, value, book)
	}
	bound, held := c.reader(kind, book)
	if !held {
		return fmt.Errorf("rulebook %q adds kind %q which this machine cannot recover",
			installedBookName(book), kind)
	}
	return readHostValue(kind, value, book, bound)
}

// readHostValue is the single door through which a Host callable is ever
// invoked. Everything the core owns is decided before the call, and nothing the
// call touches is kept afterwards.
func readHostValue(kind ValueKind, value json.RawMessage, book string, bound boundReader) error {
	if err := sanctifyRaw("component value", value); err != nil {
		return fmt.Errorf("component kind %q: %w", kind, err)
	}
	if isJSONNull(value) {
		return fmt.Errorf("value is null, which is not a value of kind %q", kind)
	}
	// encoding/json keeps the last of two identical keys and reports no error,
	// and the canonical renderer inherits that silence. A value whose object
	// repeats a key is malformed, and it is refused here — on the bytes as
	// written — rather than handed to a reader as a well-formed one.
	if err := rejectDuplicateKeys(value); err != nil {
		return fmt.Errorf("component kind %q: %w", kind, err)
	}
	// The canonical rendering is the representability gate and the ownership
	// boundary at once. It refuses floating point, a numeral that is not whole,
	// an ill-formed string, and a key that is not text; and what survives is the
	// core's own bytes, in the core's own order, sharing nothing with the caller.
	detached, err := CanonicalBytes(value)
	if err != nil {
		return fmt.Errorf("component kind %q: %w", kind, err)
	}
	if err := invokeValueReader(kind, book, bound, append(json.RawMessage(nil), detached...)); err != nil {
		return err
	}
	return nil
}

// invokeValueReader calls the Host and converts a panic into the typed Host
// failure. A panic is a broken implementation: it is not accepted, not
// concealed as a successful no-op, and not assigned an invented refusal. This
// recovers a panicking call; it does not sandbox the callable, bound its
// running time, or promise the world is usable afterwards.
func invokeValueReader(
	kind ValueKind,
	book string,
	bound boundReader,
	detached json.RawMessage,
) (err error) {
	if bound.read == nil {
		return fmt.Errorf("%w: rulebook %q binds kind %q to no callable",
			ErrHostValueReader, installedBookName(book), kind)
	}
	defer func() {
		if raised := recover(); raised != nil {
			err = &HostValueReaderError{Book: installedBookName(book), Contract: bound.contract, Panic: raised}
		}
	}()
	if refusal := bound.read(detached); refusal != nil {
		return fmt.Errorf("component kind %q: %w", kind, refusal)
	}
	return nil
}

// ValueRequirement is what one scripture requires before its values may be
// admitted, read from the raw bytes.
type ValueRequirement struct {
	ProtocolVersion string
	Rulebook        string
	Values          *ValuesDescriptor
}

// RequiredValueReaders reads a scripture's value requirement without admitting
// it. The read is raw and deliberately early: decoding into a pointer erases the
// difference between an omitted descriptor and a null one, and this opening
// refuses a null new capability rather than inferring omission from it.
//
// A Host uses this to bind callables before the world is decoded, because the
// package states its requirement inside the very bytes being judged. It is not
// an admission: what it returns is a claim, and the claim is checked again
// against the decoded declaration before any value is read.
func RequiredValueReaders(scripture []byte) (ValueRequirement, error) {
	if err := rejectDuplicateKeys(scripture); err != nil {
		return ValueRequirement{}, err
	}
	return readValueRequirement(scripture)
}

// readValueRequirement inspects original bytes after the caller has refused
// duplicate keys. DecodeRealmIn uses the same reading for both reader binding
// and comparison against the typed declaration.
func readValueRequirement(scripture []byte) (ValueRequirement, error) {
	if err := requireTimeBookValueShape(scripture); err != nil {
		return ValueRequirement{}, err
	}
	var carrier struct {
		Identity struct {
			ProtocolVersion string                     `json:"protocol_version"`
			Rulebook        string                     `json:"rulebook"`
			RulebookBinding map[string]json.RawMessage `json:"rulebook_binding"`
		} `json:"identity"`
	}
	if err := json.Unmarshal(scripture, &carrier); err != nil {
		return ValueRequirement{}, fmt.Errorf("decode aion: %w", err)
	}
	requirement := ValueRequirement{
		ProtocolVersion: carrier.Identity.ProtocolVersion,
		Rulebook:        carrier.Identity.Rulebook,
	}
	raw, present := carrier.Identity.RulebookBinding["values"]
	if !present {
		return requirement, nil
	}
	if isJSONNull(raw) {
		return ValueRequirement{}, errors.New(
			"decode aion: identity.rulebook_binding.values is null; " +
				"a package that adds no value meaning omits the field")
	}
	if !ProtocolVersionAdmitsValueReaders(requirement.ProtocolVersion) {
		return ValueRequirement{}, fmt.Errorf(
			"decode aion: protocol %q carries no values descriptor, yet this aion declares one; "+
				"an aion that names value meanings declares protocol %q",
			requirement.ProtocolVersion, ProtocolVersionValues)
	}
	const site = "aion.identity.rulebook_binding.values"
	if err := rejectInexactKeys(raw, reflect.TypeOf(ValuesDescriptor{}), site); err != nil {
		return ValueRequirement{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoded := &ValuesDescriptor{}
	if err := decoder.Decode(decoded); err != nil {
		return ValueRequirement{}, fmt.Errorf("decode aion: %s: %w", site, err)
	}
	if err := decoded.Sanctify(requirement.Rulebook); err != nil {
		return ValueRequirement{}, fmt.Errorf("decode aion: %w", err)
	}
	requirement.Values = decoded
	return requirement, nil
}

// requireTimeBookValueShape reads presence before pointer decoding can erase
// null. This is also reached by the Host's pre-admission reader binding.
func requireTimeBookValueShape(scripture []byte) error {
	var carrier struct {
		Identity struct {
			ProtocolVersion string `json:"protocol_version"`
		} `json:"identity"`
		Time map[string]json.RawMessage `json:"time"`
	}
	if err := json.Unmarshal(scripture, &carrier); err != nil {
		return fmt.Errorf("decode aion: %w", err)
	}
	raw, present := carrier.Time["book_value"]
	if !present {
		return nil
	}
	if !ProtocolVersionAdmitsTimeBookValue(carrier.Identity.ProtocolVersion) {
		return fmt.Errorf("decode aion: protocol %q carries no time.book_value", carrier.Identity.ProtocolVersion)
	}
	if isJSONNull(raw) {
		return errors.New("decode aion: time.book_value is null; omit an absent carrier")
	}
	if err := rejectInexactKeys(raw, reflect.TypeOf(TimeBookValue{}), "aion.time.book_value"); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("decode aion: time.book_value: %w", err)
	}
	if len(fields) != 2 || fields["kind"] == nil || fields["value"] == nil {
		return errors.New("decode aion: time.book_value requires exactly kind and value")
	}
	var kind ValueKind
	if err := json.Unmarshal(fields["kind"], &kind); err != nil || kind == "" {
		return errors.New("decode aion: time.book_value kind must be nonempty text")
	}
	if isJSONNull(fields["value"]) {
		return errors.New("decode aion: time.book_value value must not be null")
	}
	return nil
}

// requireDeclaredReaders proves this context binds a callable for every meaning
// a descriptor names, with the contract stated exactly. A missing or mismatched
// callable is an admission error, never a value that goes unjudged.
func (c ValueContext) requireDeclaredReaders(declared *ValuesDescriptor, book string) error {
	count := 0
	if declared != nil {
		if err := declared.Sanctify(book); err != nil {
			return err
		}
		count = len(declared.Readers)
	}
	if len(c.readers[installedBookName(book)]) != count {
		return fmt.Errorf("rulebook %q declared readers do not exactly match its bound callables", installedBookName(book))
	}
	if declared == nil {
		return nil
	}
	for _, contract := range declared.Readers {
		bound, held := c.reader(contract.Kind, book)
		if !held {
			return fmt.Errorf(
				"rulebook %q requires a value reader for kind %q, which this runtime has not been given",
				installedBookName(book), contract.Kind)
		}
		if bound.contract != contract {
			return fmt.Errorf(
				"rulebook %q requires reader %q version %q for kind %q, "+
					"which does not exactly match the bound reader %q version %q",
				installedBookName(book), contract.Implementation, contract.Version, contract.Kind,
				bound.contract.Implementation, bound.contract.Version)
		}
	}
	return nil
}

// HostValueReaderError identifies a panic in a bound Host callable. Its
// diagnostic remains local; history records only the existing failure class.
type HostValueReaderError struct {
	Book     string
	Contract ValueReaderContract
	Panic    any
}

func (e *HostValueReaderError) Error() string {
	return fmt.Sprintf("%v: rulebook %q reader %q for kind %q panicked: %v",
		ErrHostValueReader, e.Book, e.Contract.Implementation, e.Contract.Kind, e.Panic)
}

func (e *HostValueReaderError) Unwrap() error { return ErrHostValueReader }

func cloneInstalledSet(installed []string) []string {
	if installed == nil {
		return nil
	}
	return append([]string{}, installed...)
}

// HasReader reports whether this context binds a Host reader to this kind.
func (c ValueContext) HasReader(kind ValueKind, book string) bool {
	_, present := c.reader(kind, book)
	return present
}

// OwnValue owns a prospective value without invoking its reader. Reader-bound
// values must retain raw-input evidence until duplicate keys are refused, and
// the owned form must itself be renderable. Actual admission remains the
// component or argument gate.
func (c ValueContext) OwnValue(kind ValueKind, value any, book string) (any, error) {
	if !c.HasReader(kind, book) {
		return CanonicalValue(value)
	}
	if err := rejectRawValueDuplicates(reflect.ValueOf(value), 0); err != nil {
		return nil, err
	}
	owned, err := CanonicalValue(value)
	if err != nil {
		return nil, err
	}
	if _, err := CanonicalBytes(owned); err != nil {
		return nil, err
	}
	return owned, nil
}

func rejectRawValueDuplicates(value reflect.Value, depth int) error {
	if !value.IsValid() {
		return nil
	}
	if depth > 1000 {
		return errors.New("value nesting exceeds the reader JSON boundary")
	}
	if value.CanInterface() {
		if raw, ok := value.Interface().(json.RawMessage); ok {
			return rejectDuplicateKeys(raw)
		}
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !value.IsNil() {
			return rejectRawValueDuplicates(value.Elem(), depth+1)
		}
	case reflect.Map:
		keys := value.MapKeys()
		for _, key := range keys {
			if key.Kind() != reflect.String {
				return errors.New("reader value requires string map keys")
			}
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		for _, key := range keys {
			if err := rejectRawValueDuplicates(value.MapIndex(key), depth+1); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			if err := rejectRawValueDuplicates(value.Index(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		return errors.New("reader value requires owned JSON, not a native struct")
	}
	return nil
}
