package cloudfalloutaudit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	flow "github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water"
)

// checkSitePayments verifies the same exact per-site accounting contract in
// both full auditors. Their separate receiver checks supply the residuals.
func checkSitePayments(t flow.FullTrace, binding flow.Binding, residual [][]water.WaterV3SiteDemand) error {
	if len(t.SitePayments) != len(binding.Sites) || len(t.Core.FinalDry.Condensation) != len(binding.Layout.Cells) {
		return fmt.Errorf("C full audit: explicit per-site raw/cloud/residual/actual/unmet account missing")
	}
	paid := make(map[int]model.WaterV2Demand)
	for cell, c := range t.Core.FinalDry.Condensation {
		for _, p := range c.Confirmed {
			if _, ok := paid[p.SiteID]; ok {
				return fmt.Errorf("C full audit: same actual ordinary source was confirmed twice")
			}
			paid[p.SiteID] = p.Requested
		}
		if c.Cell != cell {
			return fmt.Errorf("C full audit: actual vapor payment cell changed")
		}
	}
	row := 0
	for cell, fall := range t.Cells {
		for k, o := range fall.Fall.Offers {
			s := binding.Sites[row]
			p := fall.Fall.Settled.Sites[k]
			v := residual[cell][k].Requested
			actual, ok := paid[s.ID]
			if !ok {
				return fmt.Errorf("C full audit: actual ordinary site payment missing")
			}
			for _, x := range []struct{ r, a int64 }{{v.RainKg, actual.RainKg}, {v.SnowKg, actual.SnowKg}, {v.DewKg, actual.DewKg}} {
				if x.a < 0 || x.a > x.r {
					return fmt.Errorf("C full audit: ordinary source overpaid residual same-site request")
				}
			}
			want := flow.SitePaymentTrace{SiteID: o.SiteID, Cell: cell, Original: o.Original, VaporResidual: v, VaporPaid: actual, VaporUnmet: model.WaterV2Demand{RainKg: v.RainKg - actual.RainKg, SnowKg: v.SnowKg - actual.SnowKg, DewKg: v.DewKg - actual.DewKg}, CloudRainCreditKg: p.RainCreditKg, CloudSnowCreditKg: p.SnowCreditKg, ExtraLiquidKg: p.ExtraLiquidKg, ExtraIceKg: p.ExtraIceKg}
			if t.SitePayments[row] != want {
				return fmt.Errorf("C full audit: actual same-site four-way weather/cloud payment statement differs")
			}
			row++
		}
	}
	return nil
}
