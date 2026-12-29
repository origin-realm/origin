package sensory

import (
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

func Bindings() kernel.RuntimeBindings { return rules.Bindings() }

func EffectiveAmplitudes(moment spec.WorldMoment, switchMoment, alpha, beta int64) (int64, int64) {
	return rules.EffectiveAmplitudes(moment, switchMoment, alpha, beta)
}
