package sensory

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/kernel"
)

// ProducerClaim selects the interpretation requested of this authored model.
// These are example-local claims, not protocol verbs or scientific parameters.
type ProducerClaim string

const (
	ProducerClaimAuthoredLedger       ProducerClaim = "authored-ledger"
	ProducerClaimEmpiricalRespiration ProducerClaim = "empirical-respiration"
	ProducerClaimCalibratedSurvival   ProducerClaim = "calibrated-survival"
	ProducerClaimLGMOccurrence        ProducerClaim = "lgm-occurrence"
)

// ErrProducerClaimRefused means the requested interpretation is not supported.
// It is distinct from an unavailable runtime or a failed world-state read.
var ErrProducerClaimRefused = errors.New("sensory: claim_refusal")

// ProducerClaimAnswer is only a read-only AUTHORED ledger snapshot. It is not
// a completed-run receipt, empirical observation or calibration result. All
// numerical fields of State inherit Basis; there is no RU/EU physical bridge.
type ProducerClaimAnswer struct {
	Claim        ProducerClaim `json:"claim"`
	Basis        string        `json:"basis"`
	ResourceUnit string        `json:"resource_unit"`
	EnergyUnit   string        `json:"energy_unit"`
	AlphaStatus  string        `json:"alpha_status"`
	YieldStatus  string        `json:"yield_status"`
	State        State         `json:"state"`
}

// RequestProducerClaim refuses empirical interpretations BEFORE reading any
// ledger. Refusal returns a nil answer, not synthetic quantities or numeric
// zeros disguised as empirical answers. Unknown claims also fail closed.
// Biological interpretation remains outside this identity, pending N07.
func RequestProducerClaim(claim ProducerClaim, world *kernel.Runtime) (*ProducerClaimAnswer, error) {
	var reason string
	switch claim {
	case ProducerClaimAuthoredLedger:
		// The sole supported interpretation is an authored state report.
	case ProducerClaimEmpiricalRespiration:
		reason = "empirical respiration evidence is absent"
	case ProducerClaimCalibratedSurvival:
		reason = "survival calibration is absent"
	case ProducerClaimLGMOccurrence:
		reason = "LGM occurrence evidence and historical placement are unbound"
	default:
		reason = "unsupported claim; no interpretation may be inferred from synthetic values"
	}
	if reason != "" {
		return nil, fmt.Errorf("%w: claim=%q; %s; RU/EU and alpha/y remain AUTHORED and uncalibrated",
			ErrProducerClaimRefused, claim, reason)
	}
	if world == nil {
		return nil, errors.New("sensory: authored ledger request requires a runtime")
	}
	state, err := ProducerFacts(world)
	if err != nil {
		return nil, err
	}
	return &ProducerClaimAnswer{
		Claim: claim, Basis: "AUTHORED", ResourceUnit: "RU", EnergyUnit: "EU",
		AlphaStatus: "AUTHORED_UNCALIBRATED", YieldStatus: "AUTHORED_UNCALIBRATED",
		State: state,
	}, nil
}
