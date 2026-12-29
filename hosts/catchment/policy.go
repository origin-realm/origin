package catchment

import (
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

// PolicyOracle is deterministic and reads only the sealed provider petition.
type PolicyOracle = rules.PolicyOracle

func NewPolicyOracle() *PolicyOracle { return rules.NewPolicyOracle() }

func NewExperimentPolicyOracle(policy ExperimentPolicy) *PolicyOracle {
	return rules.NewExperimentPolicyOracle(policy)
}
