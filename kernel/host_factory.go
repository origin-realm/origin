package kernel

import (
	"errors"
	"fmt"
	"maps"

	"github.com/origin-realm/origin/genesis"
)

// RealmBindingsFactory realizes the trusted Go callables selected by one
// admitted realm. The realm handle is detached from the one retained by Host.
type RealmBindingsFactory func(*genesis.SummonedRealm) (RuntimeBindings, error)

// NewHostWithRealmBindings checks and owns one structural installation whose
// executable bindings are realized separately for every admitted realm.
func NewHostWithRealmBindings(
	registry genesis.HostRegistry,
	factory RealmBindingsFactory,
	readers ...genesis.HostValueReader,
) (*Host, error) {
	ownedRegistry, err := ownHostRegistry(registry)
	if err != nil {
		return nil, err
	}
	if factory == nil {
		return nil, errors.New("kernel: host refuses a nil realm bindings factory")
	}
	ownedReaders, err := ownHostReaders(ownedRegistry, readers)
	if err != nil {
		return nil, err
	}
	return &Host{state: &hostState{
		registry: ownedRegistry,
		readers:  ownedReaders,
		factory:  factory,
	}}, nil
}

func realizeRealmBindings(
	factory RealmBindingsFactory,
	realm *genesis.SummonedRealm,
) (RuntimeBindings, error) {
	selected, err := genesis.NewHostRegistry(realm.Registry().Bindings()...)
	if err != nil {
		return RuntimeBindings{}, fmt.Errorf("kernel: retain selected realm bindings: %w", err)
	}
	detached := *realm
	bindings, err := invokeRealmBindingsFactory(factory, &detached)
	if err != nil {
		return RuntimeBindings{}, fmt.Errorf("kernel: realize realm bindings: %w", err)
	}
	owned := RuntimeBindings{
		Laws:          maps.Clone(bindings.Laws),
		Materializers: maps.Clone(bindings.Materializers),
		Projections:   maps.Clone(bindings.Projections),
		Transforms:    maps.Clone(bindings.Transforms),
	}
	if err := requireRegisteredCallables(selected, owned); err != nil {
		return RuntimeBindings{}, fmt.Errorf("kernel: realm bindings factory output: %w", err)
	}
	return owned, nil
}

func invokeRealmBindingsFactory(
	factory RealmBindingsFactory,
	realm *genesis.SummonedRealm,
) (bindings RuntimeBindings, err error) {
	defer func() {
		if raised := recover(); raised != nil {
			bindings = RuntimeBindings{}
			err = realmBindingsFactoryPanic{valueType: fmt.Sprintf("%T", raised)}
		}
	}()
	return factory(realm)
}

type realmBindingsFactoryPanic struct {
	valueType string
}

func (failure realmBindingsFactoryPanic) Error() string {
	return "realm bindings factory panicked with " + failure.valueType
}
