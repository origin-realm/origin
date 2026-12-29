package sensory

import (
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	ScenarioAligned        = rules.ScenarioAligned
	ScenarioMirrored       = rules.ScenarioMirrored
	ScenarioConstant       = rules.ScenarioConstant
	ScenarioDecoupled      = rules.ScenarioDecoupled
	ScenarioShifting       = rules.ScenarioShifting
	ScenarioUptakeRequired = rules.ScenarioUptakeRequired
	ScenarioDimensioned    = rules.ScenarioDimensioned
	ScenarioProducer       = rules.ScenarioProducer
	PolicyBaseline         = rules.PolicyBaseline
	PolicyAdaptive         = rules.PolicyAdaptive
	PolicyBlind            = rules.PolicyBlind
	SensorIntact           = rules.SensorIntact
	SensorAbsent           = rules.SensorAbsent
	SensorShuffled         = rules.SensorShuffled
	DefaultEntropySeed     = rules.DefaultEntropySeed
)

type (
	Scenario   = rules.Scenario
	Policy     = rules.Policy
	SensorMode = rules.SensorMode
	Field      = rules.Field
	Config     = rules.Config
)

func Scenarios() []Scenario { return rules.Scenarios() }

func Policies() []Policy { return rules.Policies() }

func FieldFor(scenario Scenario) (Field, error) { return rules.FieldFor(scenario) }

func NewConfig(scenario Scenario, policy Policy, sensor SensorMode, motor, adaptation bool, seed uint64) (Config, error) {
	return rules.NewConfig(scenario, policy, sensor, motor, adaptation, seed)
}

func NewConfigWithBody(body BodyKind, scenario Scenario, policy Policy, sensor SensorMode, motor, adaptation bool, seed uint64) (Config, error) {
	return rules.NewConfigWithBody(body, scenario, policy, sensor, motor, adaptation, seed)
}
