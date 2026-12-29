package sensory

import (
	"github.com/origin-realm/origin/genesis"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

func HostRegistry(config Config) (genesis.HostRegistry, error) { return rules.HostRegistry(config) }
