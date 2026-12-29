package metron

// This file owns the trusted Go Host assembly. The world is admitted only
// with these callables; no unrelated fixture law is installed.

import (
	_ "embed"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
)

//go:embed aion.json
var canonicalWorld []byte

// HostRegistry declares the exact structural surface this host offers.
func HostRegistry() (genesis.HostRegistry, error) {
	reads, writes := LawSurfaces()
	law := genesis.HostBinding{Kind: genesis.HostLaw, Implementation: Implementation, Version: WorldVersion, Reads: reads, Writes: writes}
	digest, err := genesis.SealHostBinding(law)
	if err != nil {
		return genesis.HostRegistry{}, err
	}
	law.Digest = digest

	identity := genesis.HostBinding{
		Kind: genesis.HostTransform, Implementation: IdentityTransform, Version: "1.0.0",
		Reads: []string{RequestPath, RequestIDPath, AuthorPath},
	}
	digest, err = genesis.SealHostBinding(identity)
	if err != nil {
		return genesis.HostRegistry{}, err
	}
	identity.Digest = digest

	lab := genesis.HostBinding{
		Kind: genesis.HostTransform, Implementation: LabTransform, Version: "1.0.0",
		Reads: []string{LabPath},
	}
	digest, err = genesis.SealHostBinding(lab)
	if err != nil {
		return genesis.HostRegistry{}, err
	}
	lab.Digest = digest

	return genesis.NewHostRegistry(law, identity, lab)
}

// Bindings supplies the deterministic callables for one admitted realm.
func Bindings(*genesis.SummonedRealm) (kernel.RuntimeBindings, error) {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{Implementation: WorldLaw},
		Transforms: map[string]genesis.ObservationTransform{
			IdentityTransform: ProjectIdentity,
			LabTransform:      ProjectLab,
		},
	}, nil
}

// Host composes the registry and bindings into one installation.
func Host() (*kernel.Host, error) {
	registry, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	return kernel.NewHostWithRealmBindings(registry, Bindings)
}
