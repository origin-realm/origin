package genesis

// This file is the host's answer to a realm's executable claims. A declaration
// may name an implementation, but a name is not executable authority: the host
// must independently register the exact version and semantic surface it is
// prepared to honour before the realm can be summoned.

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

// HostKind distinguishes host-offered contracts whose identifiers may otherwise
// happen to share a spelling.
type HostKind string

const (
	HostLaw          HostKind = "law"
	HostMaterializer HostKind = "materializer"
	HostProjection   HostKind = "projection"
	HostTransform    HostKind = "observation-transform"
	HostRulebook     HostKind = "rulebook"
)

// HostBinding is one implementation contract installed by the host.
//
// Digest seals this structural contract. It does not claim to hash executable
// code: verifying an executor's content is Phase 3. What it proves here is that
// the kind, version, and semantic surface were not changed after registration.
type HostBinding struct {
	Kind           HostKind
	Implementation string
	Version        string
	Digest         spec.Hash
	Reads          []string
	Writes         []string
}

type hostBindingKey struct {
	kind           HostKind
	implementation string
}

// HostBook is one book contract installed by the host.
//
// Digest seals the name, version, surface, and optional Values descriptor.
// Reader metadata and its author-stated contract digest are structural identity;
// this seal does not hash executable code or prove reader behavior.
type HostBook struct {
	Name    string
	Version string
	Surface []string
	Digest  spec.Hash
	Values  *spec.ValuesDescriptor
}

// HostRegistry is an owned set of host contracts supplied by the runtime
// host: executable implementations, and the books this host holds. Its zero
// value carries no authority.
type HostRegistry struct {
	bindings map[hostBindingKey]HostBinding
	books    map[string]HostBook
}

// SealHostBinding computes the structural seal a registration must bear.
func SealHostBinding(binding HostBinding) (spec.Hash, error) {
	normalized, err := normalizeHostBinding(binding, false)
	if err != nil {
		return "", err
	}
	return normalized.Digest, nil
}

// SealHostBook computes the structural seal a book registration must bear.
func SealHostBook(book HostBook) (spec.Hash, error) {
	normalized, err := normalizeHostBook(book, false)
	if err != nil {
		return "", err
	}
	return normalized.Digest, nil
}

// NewHostRegistry owns and verifies a set of host registrations. A duplicate
// refuses even when byte-identical: two registrars contending for one executable
// name is an authority collision, not harmless repetition.
func NewHostRegistry(bindings ...HostBinding) (HostRegistry, error) {
	return newHostRegistry(bindings, false)
}

// SealAuthoredHost seals and owns independently authored host contracts as a
// single registration. Every binding and book must have an empty Digest; use
// NewHostRegistry and OfferBooks to verify contracts that already bear seals.
// Author the offerings independently of any realm: this operation neither
// installs runtime code nor proves authority or executable behavior.
func SealAuthoredHost(bindings []HostBinding, books ...HostBook) (HostRegistry, error) {
	registry, err := newHostRegistry(bindings, true)
	if err != nil {
		return HostRegistry{}, err
	}
	if err := registry.registerBooks(books, true); err != nil {
		return HostRegistry{}, err
	}
	return registry, nil
}

func newHostRegistry(bindings []HostBinding, authored bool) (HostRegistry, error) {
	registry := HostRegistry{
		bindings: make(map[hostBindingKey]HostBinding, len(bindings)),
		books:    make(map[string]HostBook),
	}
	for _, offered := range bindings {
		if authored && offered.Digest != "" {
			return HostRegistry{}, fmt.Errorf("host: authored %s %q must not already carry a digest",
				offered.Kind, offered.Implementation)
		}
		binding, err := normalizeHostBinding(offered, !authored)
		if err != nil {
			return HostRegistry{}, err
		}
		key := hostBindingKey{kind: binding.Kind, implementation: binding.Implementation}
		if _, duplicate := registry.bindings[key]; duplicate {
			return HostRegistry{}, fmt.Errorf("host: duplicate %s implementation registration %q",
				binding.Kind, binding.Implementation)
		}
		registry.bindings[key] = binding
	}
	return registry, nil
}

// OfferBooks returns a new registry that also holds the named books. A
// duplicate name refuses even when byte-identical. The receiver is not
// mutated: a book cannot be added to an offering already taken.
func (r HostRegistry) OfferBooks(books ...HostBook) (HostRegistry, error) {
	owned := r.clone()
	if err := owned.registerBooks(books, false); err != nil {
		return HostRegistry{}, err
	}
	return owned, nil
}

// registerBooks only writes to a registry privately owned by its caller.
func (r HostRegistry) registerBooks(books []HostBook, authored bool) error {
	for _, offered := range books {
		if authored && offered.Digest != "" {
			return fmt.Errorf("host: authored %s %q must not already carry a digest",
				HostRulebook, offered.Name)
		}
		book, err := normalizeHostBook(offered, !authored)
		if err != nil {
			return err
		}
		if _, duplicate := r.books[book.Name]; duplicate {
			return fmt.Errorf("host: duplicate %s registration %q",
				HostRulebook, book.Name)
		}
		r.books[book.Name] = book
	}
	return nil
}

// Binding returns an owned registration by mechanism kind and implementation.
func (r HostRegistry) Binding(kind HostKind, implementation string) (HostBinding, bool) {
	binding, found := r.bindings[hostBindingKey{kind: kind, implementation: implementation}]
	if !found {
		return HostBinding{}, false
	}
	return cloneHostBinding(binding), true
}

// Bindings renders every registration in deterministic order as owned values.
func (r HostRegistry) Bindings() []HostBinding {
	bindings := make([]HostBinding, 0, len(r.bindings))
	for _, binding := range r.bindings {
		bindings = append(bindings, cloneHostBinding(binding))
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].Kind != bindings[j].Kind {
			return bindings[i].Kind < bindings[j].Kind
		}
		return bindings[i].Implementation < bindings[j].Implementation
	})
	return bindings
}

// Book returns an owned book contract by name.
func (r HostRegistry) Book(name string) (HostBook, bool) {
	book, found := r.books[name]
	if !found {
		return HostBook{}, false
	}
	return cloneHostBook(book), true
}

// Books renders every book registration in deterministic order as owned values.
func (r HostRegistry) Books() []HostBook {
	books := make([]HostBook, 0, len(r.books))
	for _, book := range r.books {
		books = append(books, cloneHostBook(book))
	}
	sort.Slice(books, func(i, j int) bool { return books[i].Name < books[j].Name })
	return books
}

func (r HostRegistry) clone() HostRegistry {
	owned := HostRegistry{
		bindings: make(map[hostBindingKey]HostBinding, len(r.bindings)),
		books:    make(map[string]HostBook, len(r.books)),
	}
	for key, binding := range r.bindings {
		owned.bindings[key] = cloneHostBinding(binding)
	}
	for name, book := range r.books {
		owned.books[name] = cloneHostBook(book)
	}
	return owned
}

func cloneHostBinding(binding HostBinding) HostBinding {
	binding.Reads = append([]string(nil), binding.Reads...)
	binding.Writes = append([]string(nil), binding.Writes...)
	return binding
}

func cloneHostBook(book HostBook) HostBook {
	book.Surface = append([]string(nil), book.Surface...)
	book.Values = cloneValuesDescriptor(book.Values)
	return book
}

func normalizeHostBinding(binding HostBinding, requireDigest bool) (HostBinding, error) {
	switch binding.Kind {
	case HostLaw, HostMaterializer, HostProjection, HostTransform:
	case HostRulebook:
		return HostBinding{}, fmt.Errorf("host: %s %q is not an implementation registration",
			HostRulebook, binding.Implementation)
	default:
		return HostBinding{}, fmt.Errorf("host: unknown implementation kind %q", binding.Kind)
	}
	if strings.TrimSpace(binding.Implementation) == "" || strings.TrimSpace(binding.Version) == "" {
		return HostBinding{}, errors.New("host: implementation registration lacks an id or version")
	}

	var err error
	if binding.Reads, err = canonicalSurface(binding.Reads, true); err != nil {
		return HostBinding{}, fmt.Errorf("host: %s %q read surface: %w",
			binding.Kind, binding.Implementation, err)
	}
	if binding.Writes, err = canonicalSurface(binding.Writes, false); err != nil {
		return HostBinding{}, fmt.Errorf("host: %s %q write surface: %w",
			binding.Kind, binding.Implementation, err)
	}
	expected, err := hostBindingDigest(binding)
	if err != nil {
		return HostBinding{}, err
	}
	if requireDigest && binding.Digest != expected {
		return HostBinding{}, fmt.Errorf("host: %s %q digest %q does not seal its contract %q",
			binding.Kind, binding.Implementation, binding.Digest, expected)
	}
	binding.Digest = expected
	return binding, nil
}

func canonicalSurface(paths []string, permitWorldTime bool) ([]string, error) {
	set := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		canonical := path
		if path != "world.time" || !permitWorldTime {
			var err error
			canonical, err = spec.CanonicalAddress(path)
			if err != nil {
				return nil, fmt.Errorf("%q: %w", path, err)
			}
		}
		if _, duplicate := set[canonical]; duplicate {
			return nil, fmt.Errorf("%q appears more than once after canonicalization", canonical)
		}
		set[canonical] = struct{}{}
	}
	ordered := make([]string, 0, len(set))
	for path := range set {
		ordered = append(ordered, path)
	}
	sort.Strings(ordered)
	return ordered, nil
}

func hostBindingDigest(binding HostBinding) (spec.Hash, error) {
	contract := struct {
		Kind           HostKind `json:"kind"`
		Implementation string   `json:"implementation"`
		Version        string   `json:"version"`
		Reads          []string `json:"reads"`
		Writes         []string `json:"writes"`
	}{binding.Kind, binding.Implementation, binding.Version, binding.Reads, binding.Writes}
	return spec.CanonicalDigest(contract)
}

func normalizeHostBook(book HostBook, requireDigest bool) (HostBook, error) {
	if book.Name == "" || book.Version == "" {
		return HostBook{}, errors.New("host: rulebook registration lacks a name or version")
	}
	surface, err := canonicalBookSurface(book.Surface)
	if err != nil {
		return HostBook{}, fmt.Errorf("host: %s %q surface: %w", HostRulebook, book.Name, err)
	}
	book.Surface = surface
	book.Values = cloneValuesDescriptor(book.Values)
	if err := book.Values.Sanctify(book.Name); err != nil {
		return HostBook{}, err
	}
	expected, err := hostBookDigest(book)
	if err != nil {
		return HostBook{}, err
	}
	if requireDigest && book.Digest != expected {
		return HostBook{}, fmt.Errorf("host: %s %q digest %q does not seal its contract %q",
			HostRulebook, book.Name, book.Digest, expected)
	}
	book.Digest = expected
	return book, nil
}

func canonicalBookSurface(words []string) ([]string, error) {
	if len(words) == 0 {
		return nil, errors.New("names no surface")
	}
	set := make(map[string]struct{}, len(words))
	for _, word := range words {
		if word == "" {
			return nil, errors.New("contains an empty word")
		}
		if _, duplicate := set[word]; duplicate {
			return nil, fmt.Errorf("%q appears more than once", word)
		}
		set[word] = struct{}{}
	}
	ordered := make([]string, 0, len(set))
	for word := range set {
		ordered = append(ordered, word)
	}
	sort.Strings(ordered)
	return ordered, nil
}

func hostBookDigest(book HostBook) (spec.Hash, error) {
	contract := struct {
		Kind    HostKind               `json:"kind"`
		Name    string                 `json:"name"`
		Version string                 `json:"version"`
		Surface []string               `json:"surface"`
		Values  *spec.ValuesDescriptor `json:"values,omitempty"`
	}{HostRulebook, book.Name, book.Version, book.Surface, book.Values}
	return spec.CanonicalDigest(contract)
}

// requiredHostBindings renders the executable contracts selected by one realm.
// It is kept package-private so production callers cannot manufacture a claim
// of host support by reflecting the aion back at itself.
func requiredHostBindings(realm spec.Realm) ([]HostBinding, error) {
	type bindingGroup struct {
		HostBinding
		seenReads  map[string]struct{}
		seenWrites map[string]struct{}
	}
	byKey := make(map[hostBindingKey]bindingGroup)
	add := func(binding HostBinding) error {
		key := hostBindingKey{kind: binding.Kind, implementation: binding.Implementation}
		if prior, exists := byKey[key]; exists {
			if prior.Version != binding.Version {
				return fmt.Errorf("implementation %q is required at both %q and %q",
					binding.Implementation, prior.Version, binding.Version)
			}
			// One installed implementation may serve several declarations. Their
			// executable contract is the union of those surfaces; an address shared
			// by two laws is not a duplicate host registration.
			prior.Reads, prior.seenReads = mergeRequiredHostSurface(prior.Reads, binding.Reads, prior.seenReads)
			prior.Writes, prior.seenWrites = mergeRequiredHostSurface(prior.Writes, binding.Writes, prior.seenWrites)
			byKey[key] = prior
			return nil
		}
		byKey[key] = bindingGroup{HostBinding: binding}
		return nil
	}

	for _, law := range realm.Laws.Laws {
		if err := add(HostBinding{
			Kind: HostLaw, Implementation: law.Implementation, Version: law.Version,
			Reads: law.Reads, Writes: law.Writes,
		}); err != nil {
			return nil, err
		}
	}
	for _, region := range realm.Materialization.Regions {
		if err := add(HostBinding{
			Kind: HostMaterializer, Implementation: region.Materializer, Version: region.Version,
			Writes: region.DemandPaths,
		}); err != nil {
			return nil, err
		}
	}
	for _, refinement := range realm.Materialization.Refinements {
		reads := make([]string, 0, len(refinement.SummaryConstraints))
		for _, constraint := range refinement.SummaryConstraints {
			reads = append(reads, constraint.Path)
		}
		if err := add(HostBinding{
			Kind: HostProjection, Implementation: refinement.Projection,
			Version: refinement.ProjectionVersion, Reads: reads,
		}); err != nil {
			return nil, err
		}
	}
	for _, profile := range realm.Observation.Profiles {
		for _, field := range profile.Fields {
			version, err := embeddedImplementationVersion(field.Transform)
			if err != nil {
				return nil, fmt.Errorf("observation transform %q: %w", field.Transform, err)
			}
			if err := add(HostBinding{
				Kind: HostTransform, Implementation: field.Transform,
				Version: version, Reads: []string{field.SourcePath},
			}); err != nil {
				return nil, err
			}
		}
	}

	required := make([]HostBinding, 0, len(byKey))
	for _, group := range byKey {
		normalized, err := normalizeHostBinding(group.HostBinding, false)
		if err != nil {
			return nil, err
		}
		required = append(required, normalized)
	}
	sort.Slice(required, func(i, j int) bool {
		if required[i].Kind != required[j].Kind {
			return required[i].Kind < required[j].Kind
		}
		return required[i].Implementation < required[j].Implementation
	})
	return required, nil
}

// The first merge copies and deduplicates the borrowed first declaration.
// Later merges scan only the new paths. Keep raw spellings in first-seen order
// so normalization still validates addresses and rejects canonical aliases.
func mergeRequiredHostSurface(paths, added []string, seen map[string]struct{}) ([]string, map[string]struct{}) {
	sources := [2][]string{nil, added}
	if seen == nil {
		if len(paths) == 0 && len(added) == 0 {
			return nil, nil
		}
		seen = make(map[string]struct{}, len(paths)+len(added))
		sources[0], paths = paths, nil
	}
	for _, source := range sources {
		for _, path := range source {
			if _, exists := seen[path]; exists {
				continue
			}
			seen[path] = struct{}{}
			paths = append(paths, path)
		}
	}
	return paths, seen
}

// Observation declarations in v0.1 carry the transform version in the
// implementation identifier (for example, integer-identity-v1). Other
// executable declarations carry a separate semantic version field.
func embeddedImplementationVersion(implementation string) (string, error) {
	marker := strings.LastIndex(implementation, "-v")
	if marker < 0 || marker+2 == len(implementation) {
		return "", errors.New("version is not embedded as a -v<major> suffix")
	}
	major, err := strconv.ParseUint(implementation[marker+2:], 10, 32)
	if err != nil || major == 0 {
		return "", errors.New("version is not embedded as a -v<major> suffix")
	}
	return fmt.Sprintf("%d.0.0", major), nil
}

// HostValueReader is a book-specific callable contract. Structural HostRegistry
// metadata alone supplies no value reader.
type HostValueReader struct {
	Book     string
	Contract spec.ValueReaderContract
	Read     spec.ValueReader
}

func cloneValuesDescriptor(descriptor *spec.ValuesDescriptor) *spec.ValuesDescriptor {
	if descriptor == nil {
		return nil
	}
	owned := *descriptor
	owned.Readers = append([]spec.ValueReaderContract(nil), descriptor.Readers...)
	return &owned
}

func bindValueContext(scripture []byte, host HostRegistry, readers []HostValueReader) (spec.ValueContext, error) {
	requirement, err := spec.RequiredValueReaders(scripture)
	if err != nil {
		return spec.ValueContext{}, err
	}
	// Old contracts retain the old seal-before-book-match order. New value
	// contracts must agree before a callback can admit any semantic value.
	if requirement.Values != nil {
		book, present := host.Book(requirement.Rulebook)
		if !present {
			return spec.ValueContext{}, fmt.Errorf("rulebook %q is not offered by the host", requirement.Rulebook)
		}
		left, err := spec.CanonicalBytes(requirement.Values)
		if err != nil {
			return spec.ValueContext{}, err
		}
		right, err := spec.CanonicalBytes(book.Values)
		if err != nil {
			return spec.ValueContext{}, err
		}
		if string(left) != string(right) {
			return spec.ValueContext{}, fmt.Errorf("rulebook %q values do not exactly match the Host book", requirement.Rulebook)
		}
	}
	bound := make([]spec.BoundValueReader, 0, len(readers))
	for _, reader := range readers {
		book, present := host.Book(reader.Book)
		if !present || book.Values == nil {
			return spec.ValueContext{}, fmt.Errorf("reader for %q has no offered value contract", reader.Book)
		}
		matched := false
		for _, contract := range book.Values.Readers {
			if contract == reader.Contract {
				matched = true
			}
		}
		if !matched {
			return spec.ValueContext{}, fmt.Errorf("reader for %q does not exactly match its offered contract", reader.Book)
		}
		bound = append(bound, spec.BoundValueReader{Book: reader.Book, Contract: reader.Contract, Read: reader.Read})
	}
	return spec.NewValueContext(offeredRulebooks(host), bound...)
}
