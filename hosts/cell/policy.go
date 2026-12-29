package sensory

import (
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	TumblePeriod = rules.TumblePeriod
)

type (
	PolicyOracle = rules.PolicyOracle
)

func NewPolicyOracle(config Config) *PolicyOracle { return rules.NewPolicyOracle(config) }

func Decide(policy Policy, adaptation bool, seed uint64, sensed Sensed, summary MemorySummary) (string, error) {
	return rules.Decide(policy, adaptation, seed, sensed, summary)
}

func Draw(seed, index uint64) uint64 { return rules.Draw(seed, index) }
