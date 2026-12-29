package catchment

import (
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

type (
	State                   = rules.State
	PublicState             = rules.PublicState
	InspectionMemory        = rules.InspectionMemory
	ActionMemory            = rules.ActionMemory
	ExperimentMemory        = rules.ExperimentMemory
	Memory                  = rules.Memory
	ExperimentMemorySummary = rules.ExperimentMemorySummary
	MemorySummary           = rules.MemorySummary
)

func Facts(runtime *kernel.Runtime) (State, error) { return rules.Facts(runtime) }

func RequestFor(moment spec.WorldMoment, memory Memory) resident.Request {
	return rules.RequestFor(moment, memory)
}

func RequestForExperiment(moment spec.WorldMoment, memory Memory) resident.Request {
	return rules.RequestForExperiment(moment, memory)
}

func PrayerFor(moment spec.WorldMoment, choiceID string, memory Memory) (spec.Prayer, error) {
	return rules.PrayerFor(moment, choiceID, memory)
}

func ProposalPrayer(envelope *spec.SubmissionEnvelope) (spec.Prayer, error) {
	return rules.ProposalPrayer(envelope)
}

func LatestPercept(history []chronos.AionDecree) (spec.Percept, error) {
	return rules.LatestPercept(history)
}

func PublicFromPercept(percept spec.Percept) (PublicState, error) {
	return rules.PublicFromPercept(percept)
}

func ApplyMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, history []chronos.AionDecree) (Memory, error) {
	return rules.ApplyMemory(memory, moment, choice, outcome, history)
}

func ApplyExperimentMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, record resident.Record, history []chronos.AionDecree) (Memory, error) {
	return rules.ApplyExperimentMemory(memory, moment, choice, outcome, record, history)
}

func EqualCanonical(left, right any) error { return rules.EqualCanonical(left, right) }
