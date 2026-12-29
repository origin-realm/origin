package sensory

import (
	"context"
	"errors"
	"fmt"
	"github.com/origin-realm/origin/kernel"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

type (
	ChoiceCounts = rules.ChoiceCounts
	Summary      = rules.Summary
	Trial        = rules.Trial
)

func NewMemoryRuntime(execution Execution) (*kernel.Runtime, error) {
	return rules.NewMemoryRuntime(execution)
}

func Simulate(ctx context.Context, execution Execution) (Trial, error) {
	return rules.Simulate(ctx, execution)
}

func SimulatePrefix(ctx context.Context, execution Execution, moments int) (Trial, error) {
	return rules.SimulatePrefix(ctx, execution, moments)
}

func SimulateScript(ctx context.Context, execution Execution, script []string) (Trial, error) {
	return rules.SimulateScript(ctx, execution, script)
}

// SuiteConfigs is the matched comparison matrix: every authored habitat under
// every controller, with the receptor intact and movement enabled.
func SuiteConfigs() ([]Config, error) {
	var configs []Config
	for _, scenario := range Scenarios() {
		for _, policy := range Policies() {
			config, err := NewConfig(scenario, policy, SensorIntact, true, true, DefaultEntropySeed)
			if err != nil {
				return nil, err
			}
			configs = append(configs, config)
		}
	}
	return configs, nil
}

// AblationConfigs are the controls: the adaptive controller with its receptor
// removed, its receptor shuffled, its movement disabled and its adaptation
// disabled, under every habitat.
func AblationConfigs() ([]Config, error) {
	var configs []Config
	for _, scenario := range Scenarios() {
		variants := []struct {
			sensor     SensorMode
			motor      bool
			adaptation bool
		}{
			{SensorAbsent, true, true},
			{SensorShuffled, true, true},
			{SensorIntact, false, true},
			{SensorIntact, true, false},
		}
		for _, variant := range variants {
			config, err := NewConfig(scenario, PolicyAdaptive, variant.sensor, variant.motor, variant.adaptation, DefaultEntropySeed)
			if err != nil {
				return nil, err
			}
			configs = append(configs, config)
		}
	}
	return configs, nil
}

// RunTrials executes a list of sealed configurations in their given order.
func RunTrials(ctx context.Context, configs []Config) ([]Trial, error) {
	trials := make([]Trial, 0, len(configs))
	for _, config := range configs {
		execution, err := PlanFor(config)
		if err != nil {
			return nil, err
		}
		trial, err := Simulate(ctx, execution)
		if err != nil {
			return nil, fmt.Errorf("sensory: %s/%s: %w", config.Scenario, config.Policy, err)
		}
		trials = append(trials, trial)
	}
	if len(trials) == 0 {
		return nil, errors.New("sensory: no trial was requested")
	}
	return trials, nil
}
