package sensory

import (
	"github.com/origin-realm/origin/kernel"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	ProducerAionID       = rules.ProducerAionID
	SubjectPrecursor     = rules.SubjectPrecursor
	SubjectProductionCut = rules.SubjectProductionCut
	PrecursorPath        = rules.PrecursorPath
	ProductionCutPath    = rules.ProductionCutPath
)

type (
	ProducerState = rules.ProducerState
)

func ProducerFacts(world *kernel.Runtime) (State, error) { return rules.ProducerFacts(world) }
