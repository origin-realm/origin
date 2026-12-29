package sensory

import (
	"github.com/origin-realm/origin/kernel"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	ExchangePath = rules.ExchangePath
)

type (
	Exchange = rules.Exchange
)

func ExchangeFacts(world *kernel.Runtime) (Exchange, error) { return rules.ExchangeFacts(world) }
