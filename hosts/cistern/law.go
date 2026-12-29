package cistern

import (
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	rules "github.com/origin-realm/origin/worldpack/cistern"
)

// Bindings supplies the deterministic implementations installed by this host.
func Bindings() kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			AdjustImplementation: rules.Adjust,
			WaitImplementation: func(genesis.LawInvocation) (genesis.LawImplementationResult, error) {
				return genesis.LawImplementationResult{Values: map[string]any{}}, nil
			},
		},
		Materializers: map[string]genesis.MaterializerImplementation{},
		Projections:   map[string]genesis.ProjectionImplementation{},
		Transforms: map[string]genesis.ObservationTransform{
			IdentityTransform: func(invocation genesis.ObservationInvocation) (any, error) {
				value, err := rules.Whole(invocation.Value)
				if err != nil {
					return nil, err
				}
				return value, nil
			},
		},
	}
}
