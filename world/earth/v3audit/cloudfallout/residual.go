package cloudfalloutaudit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

type ResidualRequest struct {
	SiteID string
	Vapor  model.WaterV2Demand
}

// Only actual received cloud of the SAME site and phase reduces P. Dew/frost
// remains gas-funded, and positive E was paid at the original earlier seam.
// Settlement must already have passed CheckSettlement against material proofs.
func CheckResidualRequests(a Authorization, settled cloud.FalloutSettlementV3, actual []ResidualRequest) error {
	if !a.valid || len(actual) != len(a.forecast.opening.Requests) || len(settled.Sites) != len(actual) {
		return fmt.Errorf("C fallout audit: complete actual residual P/dew request set missing")
	}
	for i, r := range a.forecast.opening.Requests {
		paid := settled.Sites[i]
		raw, ok := a.raw[r.SiteID]
		if !ok || paid.SiteID != r.SiteID || paid.RainCreditKg < 0 || paid.RainCreditKg > raw.RainKg || paid.SnowCreditKg < 0 || paid.SnowCreditKg > raw.SnowKg {
			return fmt.Errorf("C fallout audit: cloud credit crossed site/phase")
		}
		want := ResidualRequest{SiteID: r.SiteID, Vapor: model.WaterV2Demand{RainKg: raw.RainKg - paid.RainCreditKg, SnowKg: raw.SnowKg - paid.SnowCreditKg, DewKg: raw.DewKg}}
		if actual[i] != want {
			return fmt.Errorf("C fallout audit: ordinary P/dew used forecast credit, cloud-funded dew or paid E twice")
		}
	}
	return nil
}
