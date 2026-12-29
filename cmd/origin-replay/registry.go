package main

// This file is the registry: the explicit, closed list of aions this binary
// carries the Go to honour. A scripture is not matched to an implementation by
// searching; an aion this build does not carry is refused by name. An aion
// enters this map only together with the host that answers its laws and the
// deterministic bindings that implement them, because a verification of an
// aion whose laws have no implementation would compare a world against nothing.

import (
	"sort"
	"strings"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"

	"github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	basaltcove "github.com/origin-realm/origin/kosmos/aions/basalt-cove"
)

// implementation is one in-tree aion this binary can honour: the host that
// answers its declared implementations, the deterministic bindings a fresh
// replay runtime is composed from, and the declared standing its evidence is
// carved under.
type implementation struct {
	// name is the short name this build calls the aion in refusals.
	name string

	// host supplies the executable surface the summoning binds the aion's
	// declared implementations to.
	host func() (genesis.HostRegistry, error)

	// bindings supplies the deterministic law implementations the fresh
	// replay runtime is composed from.
	bindings func(*genesis.SummonedRealm) kernel.RuntimeBindings

	// run and resident are the declared standing the aion's evidence is
	// carved under, used when the caller names none.
	run      spec.RunID
	resident spec.SelfID
}

// registry is keyed by the aion's declared identity — the name the scripture
// gives itself. Basalt Cove is the first entry because it is the aion whose
// carved evidence exists and whose golden runs are pinned; an aion arrives
// here when its RuntimeBindings do, and not before.
var registry = map[spec.RealmID]implementation{
	atlas.WorldID: {
		name:     "atlas",
		host:     atlas.HostRegistry,
		bindings: atlas.RuntimeBindings,
		run:      atlas.RunID,
		resident: atlas.Bridge,
	},
	"sol-iii.closure.basalt-cove": {
		name:     "basalt-cove",
		host:     basaltcove.HostRegistry,
		bindings: basaltcove.RuntimeBindings,
		run:      basaltcove.GoldenTier7Run,
		resident: basaltcove.Tier7Self,
	},
}

// registeredList names the registered aions in deterministic order, for the
// refusal that tells an operator what this binary does carry.
func registeredList() string {
	names := make([]string, 0, len(registry))
	for id := range registry {
		names = append(names, string(id))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
