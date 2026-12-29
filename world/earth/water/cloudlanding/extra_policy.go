package cloudlanding

import "fmt"

// StableExtraPolicyV1 keeps cloud.FalloutRecipeV3 unchanged. The old-cloud
// rate is based on ECMWF IFS Cy48r1 §7.3.2 (Sundqvist option 1, liquid) and
// §7.3.13 (constant cloud-ice fall speed), reduced to the already pinned
// one-column model. This policy chooses a receiver, not a new rate or quota.
// https://www.ecmwf.int/sites/default/files/2023-06/Part-IV-Physical-Processes.pdf#page=122
const StableExtraPolicyV1 = "old-cloud-local-receiver-first-phase-extra/1"

// EnableStableExtra is for the new pinned identity only. Positive permission
// is not acceptance: the exact bare soil, wet, shelf, or grounded adapter
// must still prove a real local receiving stock and any required phase heat.
// Existing request-only profiles do not call this function.
func EnableStableExtra(policy string, offer Offer) (Offer, error) {
	if policy != StableExtraPolicyV1 || !offer.valid() {
		return Offer{}, fmt.Errorf("cloud landing: unbound stable extra policy or invalid old-cloud site offer")
	}
	offer.ExtraLiquid, offer.ExtraIce = true, true
	return offer, nil
}
