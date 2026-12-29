// Package solar wires a Lagrangian stellar model and an independent
// backwards 10-body calculation to native ORIGIN law calls.
package solar

import (
	"github.com/origin-realm/origin/hosts/solar/ledger"
	model "github.com/origin-realm/origin/world/solar"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// The state specification, initial composition, step sizes and numerical
// laws are frozen together at v1. Keep this entry point for v1 histories.
func SolarV1() ledger.Rule { return legacyRule(model.SolarV1()) }

// SolarV2 changes only the stellar law. The orbit and journal format are
// unchanged; the two solar realms have different genesis and rule IDs.
func SolarV2() ledger.Rule { return legacyRule(model.SolarV2()) }

func OrbitV1() ledger.Rule { return legacyRule(model.OrbitV1()) }

func legacyRule(r timeline.Rule) ledger.Rule {
	return ledger.Rule{Kind: r.Kind, Steps: r.Steps, Initial: r.Initial, Next: r.Next}
}
