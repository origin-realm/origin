package kernel

import (
	"errors"
	"fmt"
	"maps"
	"sort"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// Host is one checked installation of structural contracts, value readers, and
// either static or deferred per-realm trusted Go callables. Its private state
// survives replacement of the exported handle.
type Host struct {
	state *hostState
}

type hostState struct {
	registry genesis.HostRegistry
	bindings RuntimeBindings
	readers  []genesis.HostValueReader
	factory  RealmBindingsFactory
}

// HostedRealm is one admitted realm joined to the installation that admitted it.
type HostedRealm struct {
	state *hostedRealmState
}

type hostedRealmState struct {
	realm *genesis.SummonedRealm
	host  *hostState
}

// NewHost checks and owns one complete trusted Go installation without running
// any installed callback.
func NewHost(
	registry genesis.HostRegistry,
	bindings RuntimeBindings,
	readers ...genesis.HostValueReader,
) (*Host, error) {
	ownedRegistry, err := ownHostRegistry(registry)
	if err != nil {
		return nil, err
	}
	ownedBindings := RuntimeBindings{
		Laws:          maps.Clone(bindings.Laws),
		Materializers: maps.Clone(bindings.Materializers),
		Projections:   maps.Clone(bindings.Projections),
		Transforms:    maps.Clone(bindings.Transforms),
	}
	if err := requireRegisteredCallables(ownedRegistry, ownedBindings); err != nil {
		return nil, err
	}
	ownedReaders, err := ownHostReaders(ownedRegistry, readers)
	if err != nil {
		return nil, err
	}
	return &Host{state: &hostState{
		registry: ownedRegistry,
		bindings: ownedBindings,
		readers:  ownedReaders,
	}}, nil
}

func ownHostRegistry(registry genesis.HostRegistry) (genesis.HostRegistry, error) {
	owned, err := genesis.NewHostRegistry(registry.Bindings()...)
	if err != nil {
		return genesis.HostRegistry{}, err
	}
	return owned.OfferBooks(registry.Books()...)
}

func requireRegisteredCallables(registry genesis.HostRegistry, bindings RuntimeBindings) error {
	registered := make(map[genesis.HostKind]map[string]struct{})
	for _, offered := range registry.Bindings() {
		if registered[offered.Kind] == nil {
			registered[offered.Kind] = make(map[string]struct{})
		}
		registered[offered.Kind][offered.Implementation] = struct{}{}
	}
	for _, kind := range []genesis.HostKind{
		genesis.HostLaw,
		genesis.HostMaterializer,
		genesis.HostTransform,
		genesis.HostProjection,
	} {
		names := make(map[string]struct{}, len(registered[kind]))
		for name := range registered[kind] {
			names[name] = struct{}{}
		}
		for _, name := range installedCallableNames(bindings, kind) {
			names[name] = struct{}{}
		}
		ordered := make([]string, 0, len(names))
		for name := range names {
			ordered = append(ordered, name)
		}
		sort.Strings(ordered)
		for _, name := range ordered {
			_, claimed := registered[kind][name]
			present, callable := installedCallable(bindings, kind, name)
			switch {
			case !claimed:
				return fmt.Errorf("kernel: host %s callable %q has no matching registration", kind, name)
			case !present:
				return fmt.Errorf("kernel: host lacks %s callable %q", kind, name)
			case !callable:
				return fmt.Errorf("kernel: host has nil %s callable %q", kind, name)
			}
		}
	}
	return nil
}

func installedCallableNames(bindings RuntimeBindings, kind genesis.HostKind) []string {
	var names []string
	switch kind {
	case genesis.HostLaw:
		names = make([]string, 0, len(bindings.Laws))
		for name := range bindings.Laws {
			names = append(names, name)
		}
	case genesis.HostMaterializer:
		names = make([]string, 0, len(bindings.Materializers))
		for name := range bindings.Materializers {
			names = append(names, name)
		}
	case genesis.HostProjection:
		names = make([]string, 0, len(bindings.Projections))
		for name := range bindings.Projections {
			names = append(names, name)
		}
	case genesis.HostTransform:
		names = make([]string, 0, len(bindings.Transforms))
		for name := range bindings.Transforms {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func installedCallable(bindings RuntimeBindings, kind genesis.HostKind, name string) (bool, bool) {
	switch kind {
	case genesis.HostLaw:
		callable, present := bindings.Laws[name]
		return present, callable != nil
	case genesis.HostMaterializer:
		callable, present := bindings.Materializers[name]
		return present, callable != nil
	case genesis.HostProjection:
		callable, present := bindings.Projections[name]
		return present, callable != nil
	case genesis.HostTransform:
		callable, present := bindings.Transforms[name]
		return present, callable != nil
	default:
		return false, false
	}
}

func ownHostReaders(registry genesis.HostRegistry, readers []genesis.HostValueReader) ([]genesis.HostValueReader, error) {
	owned := append([]genesis.HostValueReader(nil), readers...)
	sort.Slice(owned, func(left, right int) bool {
		if owned[left].Book != owned[right].Book {
			return owned[left].Book < owned[right].Book
		}
		return owned[left].Contract.Kind < owned[right].Contract.Kind
	})

	expected := make(map[string]map[spec.ValueKind]spec.ValueReaderContract)
	books := registry.Books()
	bookNames := make([]string, 0, len(books))
	for _, book := range books {
		bookNames = append(bookNames, book.Name)
		if book.Values == nil {
			continue
		}
		byKind := make(map[spec.ValueKind]spec.ValueReaderContract, len(book.Values.Readers))
		for _, contract := range book.Values.Readers {
			byKind[contract.Kind] = contract
		}
		expected[book.Name] = byKind
	}

	bound := make([]spec.BoundValueReader, 0, len(owned))
	seen := make(map[string]map[spec.ValueKind]struct{})
	for _, reader := range owned {
		byKind, offered := expected[reader.Book]
		contract, matched := byKind[reader.Contract.Kind]
		if !offered || !matched {
			return nil, fmt.Errorf("kernel: host reader for book %q kind %q has no offered contract",
				reader.Book, reader.Contract.Kind)
		}
		if contract != reader.Contract {
			return nil, fmt.Errorf("kernel: host reader for book %q kind %q does not exactly match its offered contract",
				reader.Book, reader.Contract.Kind)
		}
		if _, present := seen[reader.Book]; !present {
			seen[reader.Book] = make(map[spec.ValueKind]struct{})
		}
		if _, duplicate := seen[reader.Book][reader.Contract.Kind]; duplicate {
			return nil, fmt.Errorf("kernel: host reader for book %q kind %q is duplicated",
				reader.Book, reader.Contract.Kind)
		}
		seen[reader.Book][reader.Contract.Kind] = struct{}{}
		bound = append(bound, spec.BoundValueReader{
			Book: reader.Book, Contract: reader.Contract, Read: reader.Read,
		})
	}
	for _, book := range books {
		if book.Values == nil {
			continue
		}
		for _, contract := range book.Values.Readers {
			if _, present := seen[book.Name][contract.Kind]; !present {
				return nil, fmt.Errorf("kernel: host lacks reader for book %q kind %q", book.Name, contract.Kind)
			}
		}
	}
	if _, err := spec.NewValueContext(bookNames, bound...); err != nil {
		return nil, err
	}
	return owned, nil
}

// Summon admits scripture through the existing loader and retains the captured
// installation even if a trusted reader or bindings factory replaces the
// exported Host handle during synchronous reentry.
func (host *Host) Summon(scripture []byte) (*HostedRealm, error) {
	if host == nil || host.state == nil {
		return nil, errors.New("kernel: host refuses an invalid handle")
	}
	state := host.state
	realm, err := genesis.SummonRealmWithValues(scripture, state.registry, state.readers...)
	if err != nil {
		return nil, err
	}
	hostedState := state
	if state.factory != nil {
		bindings, err := realizeRealmBindings(state.factory, realm)
		if err != nil {
			return nil, err
		}
		hostedState = &hostState{
			registry: state.registry,
			bindings: bindings,
			readers:  state.readers,
		}
	}
	return &HostedRealm{state: &hostedRealmState{realm: realm, host: hostedState}}, nil
}

// Realm returns a replaceable view without exposing the admitted realm retained
// by runtime construction.
func (hosted *HostedRealm) Realm() *genesis.SummonedRealm {
	if hosted == nil || hosted.state == nil || hosted.state.realm == nil {
		return nil
	}
	realm := *hosted.state.realm
	return &realm
}

// NewRuntime composes a fresh runtime from this realm's captured installation.
func (hosted *HostedRealm) NewRuntime(run spec.RunID, resident spec.SelfID) (*Runtime, error) {
	state, err := hosted.validState()
	if err != nil {
		return nil, err
	}
	return NewRuntime(state.realm, run, resident, state.host.bindings)
}

// NewRuntimeOnStone composes a runtime on the caller's existing stone.
func (hosted *HostedRealm) NewRuntimeOnStone(
	run spec.RunID,
	resident spec.SelfID,
	stone *chronos.Ledger,
) (*Runtime, error) {
	state, err := hosted.validState()
	if err != nil {
		return nil, err
	}
	return NewRuntimeOnStone(state.realm, run, resident, state.host.bindings, stone)
}

// ResumeRuntime verifies and resumes a run with this realm's captured installation.
// An exclusively owned native journal opened for intact writing may finish one
// verified final request. Readers and other openers require complete history.
func (hosted *HostedRealm) ResumeRuntime(
	run spec.RunID,
	resident spec.SelfID,
	stone *chronos.Ledger,
) (*Runtime, error) {
	state, err := hosted.validState()
	if err != nil {
		return nil, err
	}
	return resumeRuntime(state.realm, run, resident, state.host.bindings, stone, true)
}

func (hosted *HostedRealm) validState() (*hostedRealmState, error) {
	if hosted == nil || hosted.state == nil || hosted.state.realm == nil || hosted.state.host == nil {
		return nil, errors.New("kernel: hosted realm refuses an invalid handle")
	}
	return hosted.state, nil
}
