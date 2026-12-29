package sensory

import (
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	ChoiceRun    = rules.ChoiceRun
	ChoiceTumble = rules.ChoiceTumble
	ChoiceFeed   = rules.ChoiceFeed
	ChoiceHold   = rules.ChoiceHold
)

type (
	State         = rules.State
	Sensed        = rules.Sensed
	ActionMemory  = rules.ActionMemory
	Memory        = rules.Memory
	ActionDigest  = rules.ActionDigest
	MemorySummary = rules.MemorySummary
)

const memoryVersion = rules.MemoryVersion

func Facts(runtime *kernel.Runtime) (State, error) { return rules.Facts(runtime) }

func InitialMemory(config Config) Memory { return rules.InitialMemory(config) }

func RequestFor(moment spec.WorldMoment, memory Memory) resident.Request {
	return rules.RequestFor(moment, memory)
}

func PrayerFor(moment spec.WorldMoment, choiceID string, memory Memory) (spec.Prayer, error) {
	return rules.PrayerFor(moment, choiceID, memory)
}

func ProposalPrayer(envelope *spec.SubmissionEnvelope) (spec.Prayer, error) {
	return rules.ProposalPrayer(envelope)
}

func SensedFromPercept(percept spec.Percept) (Sensed, error) {
	return rules.SensedFromPercept(percept)
}

func ApplyMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, record resident.Record) (Memory, error) {
	return rules.ApplyMemory(memory, moment, choice, outcome, record)
}

func EqualCanonical(left, right any) error { return rules.EqualCanonical(left, right) }
