package catchment

import (
	"github.com/origin-realm/origin/genesis"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

func HostRegistry() (genesis.HostRegistry, error) { return rules.HostRegistry() }
