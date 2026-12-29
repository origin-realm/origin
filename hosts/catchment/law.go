package catchment

import (
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

func Bindings() kernel.RuntimeBindings { return rules.BindingsForRain(legacyRain) }

func legacyRain(moment spec.WorldMoment) bool { return RainMoments[moment] }
