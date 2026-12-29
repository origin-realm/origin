package v3

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// cloudFalloutPlanning holds the staged inputs and receipts for one cloud plan.
// Its presence, not the contents of the input maps, selects cloud planning.
type cloudFalloutPlanning struct {
	changes CloudFalloutPlanInput
	capture *CloudFalloutPlanResult
}

func (c *cloudFalloutPlanning) applyResidualRequests(requests []water.WaterV3SiteDemand) error {
	for i, original := range requests {
		remaining, ok := c.changes.Requests[original.SiteID]
		if !ok || min(remaining.RainKg, remaining.SnowKg, remaining.DewKg) < 0 || remaining.RainKg > original.Requested.RainKg || remaining.SnowKg > original.Requested.SnowKg || remaining.DewKg != original.Requested.DewKg || remaining.EvapKg != 0 {
			return fmt.Errorf("v3 cloud fallout: missing/changed residual site %d", original.SiteID)
		}
		requests[i].Requested = remaining
	}
	return nil
}

func (c *cloudFalloutPlanning) consumeBarePrior(siteID int, opening water.DryStateV3) water.DryStateV3 {
	if override, ok := c.changes.BarePrior[siteID]; ok {
		opening = override
	}
	c.capture.BareConsumed[siteID] = opening
	return opening
}

func (c *cloudFalloutPlanning) consumeFixedPrior(supportID int, opening water.IceSupportStockV3, prior *water.IceSupportStockV3) error {
	if override, ok := c.changes.FixedPrior[supportID]; ok {
		if err := validateCloudFalloutIcePrior(opening, override); err != nil {
			return err
		}
		opening = override
	}
	*prior = opening
	c.capture.FixedConsumed[supportID] = opening
	return nil
}

func (c *cloudFalloutPlanning) mergeRunoff(ordinary []runoff.RunoffInput) ([]runoff.RunoffInput, error) {
	c.capture.OrdinaryRunoff = slices.Clone(ordinary)
	return MergeCloudFalloutRunoff(c.changes.ExtraRunoff, ordinary)
}

func (p *Physical) cloudFalloutWetDeposits(cut string, site physicalSite, paid model.WaterV2Demand, surface heat.SurfaceResultV3, changes CloudFalloutPlanInput) ([]wetstep.Posting, []WetDeposit, error) {
	return p.planWetDeposits(cut, site, paid, surface, &changes)
}

// Limit before quoting. Re-reading a node after the old-cloud receipt would
// prorate the same apparent warm stock again; that is not a new source grant.
func limitCloudFalloutOpenSnow(node int, requested int64, caps map[int]model.WideJ) (int64, error) {
	if requested < 0 {
		return 0, fmt.Errorf("v3 cloud fallout: negative ordinary snow request")
	}
	capJ, ok := caps[node]
	if !ok {
		return requested, nil
	}
	if capJ.High < 0 {
		return 0, fmt.Errorf("v3 cloud fallout: negative shared wet heat remainder")
	}
	kg := new(big.Int).Quo(capJ.BigInt(), big.NewInt(model.FusionJPerKg))
	if kg.IsInt64() {
		return min(requested, kg.Int64()), nil
	}
	return requested, nil
}
