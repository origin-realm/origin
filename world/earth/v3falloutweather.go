package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

type v3FalloutWeatherPoint struct {
	Cell                   int                          `json:"cell"`
	AreaM2                 int64                        `json:"area_m2"`
	OpeningVaporKg         int64                        `json:"opening_vapor_kg"`
	ActualEvapKg           int64                        `json:"actual_evap_kg"`
	VaporForOrdinaryP      int64                        `json:"vapor_for_ordinary_precipitation_kg"`
	VaporAfterOrdinaryP    int64                        `json:"vapor_after_ordinary_precipitation_kg"`
	OrdinaryRainKg         int64                        `json:"ordinary_vapor_rain_kg"`
	OrdinarySnowKg         int64                        `json:"ordinary_vapor_snow_kg"`
	OrdinaryDewKg          int64                        `json:"ordinary_vapor_dew_kg"`
	SourceRequest          model.WaterV2Demand          `json:"source_request"`
	OldCloudPaidLiquidKg   int64                        `json:"old_cloud_paid_liquid_kg"`
	OldCloudPaidIceKg      int64                        `json:"old_cloud_paid_ice_kg"`
	OldCloudHeldLiquidKg   int64                        `json:"old_cloud_unpaid_scheduled_liquid_kg"`
	OldCloudHeldIceKg      int64                        `json:"old_cloud_unpaid_scheduled_ice_kg"`
	OldCloudPaidSites      []cloud.FalloutSitePaymentV3 `json:"old_cloud_credited_sites"`
	OldCloudIntoReceiversJ model.WideJ                  `json:"old_cloud_phase_enthalpy_into_receivers_j"`
	VaporRainLatentJ       string                       `json:"ordinary_vapor_rain_latent_into_air_j"`
	VaporSnowLatentJ       string                       `json:"ordinary_vapor_snow_latent_into_air_j"`
	HorizontalDryAirJ      string                       `json:"horizontal_dry_air_j"`
	HorizontalVaporKg      int64                        `json:"horizontal_vapor_kg"`
	CloudPhase             cloud.PhaseReceipt           `json:"subsequent_cloud_phase"`
	AfterAirK              float64                      `json:"post_cloud_air_k"`
	LandMK                 *int32                       `json:"land_mk"`
	Radiation              heat.V3RadiationTerms        `json:"gross_radiation_bands"`
	DryExchange            *heat.DryExchangeTermsV3     `json:"dry_surface_into_air"`
	Wet                    []v3FalloutWeatherWet        `json:"wet_surface"`
}

type v3FalloutWeatherWet struct {
	Node            int                      `json:"node"`
	LiquidContactMK *int32                   `json:"last_liquid_contact_mk"`
	IceSkinMK       *int32                   `json:"ice_skin_mk"`
	ActualExchange  *heat.WetExchangeTermsV3 `json:"wet_surface_into_air"`
}

func captureV3FalloutWeather(grid model.Grid, before cloudfallout.State, result cloudfallout.DayResult, day int) ([]v3FalloutWeatherPoint, error) {
	doy := calendarFor(day).DayOfYear
	if doy != 120 && (doy < 182 || doy > 212) {
		return nil, nil
	}
	indices := [...]int{1601, 1671, 1823, 2198}
	if grid.Rows != 36 || grid.Cols != 72 || len(grid.Cells) != 2592 {
		return nil, fmt.Errorf("earth V3 fallout: diagnostic sample requires its declared g0 source geometry")
	}
	n := len(grid.Cells)
	core := result.Trace.Core
	if len(before.Core.Dry) != n || len(result.Trace.Cells) != n || len(result.Trace.FinalTemperature) != n ||
		len(result.Trace.OriginalSeam.Requests) != n || len(core.Prepared.Dry) != n || len(core.Air.VaporKg) != n ||
		len(core.FinalDry.Condensation) != n || len(core.Prepared.Surface) != n {
		return nil, fmt.Errorf("earth V3 fallout: selected heat and rainfall locations have incomplete source trace")
	}
	points := make([]v3FalloutWeatherPoint, len(indices))
	var horizontal [len(indices)]big.Int
	for i, cell := range indices {
		trace := result.Trace.Cells[cell]
		paid := core.FinalDry.Condensation[cell]
		opening := before.Core.Dry[cell].VaporKg
		afterE, beforeP := core.Prepared.Dry[cell].VaporKg, core.Air.VaporKg[cell]
		if paid.Cell != cell || paid.RemainingVaporKg != trace.OrdinaryVaporKg || afterE < opening ||
			beforeP-paid.Paid.RainKg-paid.Paid.SnowKg-paid.Paid.DewKg != paid.RemainingVaporKg {
			return nil, fmt.Errorf("earth V3 fallout: selected cell %d does not tie original air or paid precipitation", cell)
		}
		fall := trace.Fall.Settled
		surface := core.Prepared.Surface[cell]
		land := result.Trace.FinalTemperature[cell]
		p := &points[i]
		*p = v3FalloutWeatherPoint{Cell: cell, AreaM2: grid.Cells[cell].AreaM2, OpeningVaporKg: opening,
			ActualEvapKg: afterE - opening, VaporForOrdinaryP: beforeP, VaporAfterOrdinaryP: paid.RemainingVaporKg,
			OrdinaryRainKg: paid.Paid.RainKg, OrdinarySnowKg: paid.Paid.SnowKg, OrdinaryDewKg: paid.Paid.DewKg,
			SourceRequest: result.Trace.OriginalSeam.Requests[cell].Requested, OldCloudPaidLiquidKg: fall.AcceptedLiquidKg,
			OldCloudPaidIceKg: fall.AcceptedIceKg, OldCloudHeldLiquidKg: fall.UnacceptedScheduledLiquidKg,
			OldCloudHeldIceKg: fall.UnacceptedScheduledIceKg, OldCloudPaidSites: fall.Sites, OldCloudIntoReceiversJ: fall.PhaseOutJ,
			VaporRainLatentJ:  v3FalloutLatentJ(paid.Paid.RainKg, model.VaporizationJPerKg),
			VaporSnowLatentJ:  v3FalloutLatentJ(paid.Paid.SnowKg, model.VaporizationJPerKg+model.FusionJPerKg),
			HorizontalVaporKg: beforeP - afterE, CloudPhase: trace.Final.Phase, AfterAirK: trace.AfterAirK,
			Radiation: surface.Dry.Bands}
		if land.LandMK > 0 {
			p.LandMK = &land.LandMK
		}
		if surface.Dry.Exchange.Captured {
			p.DryExchange = &surface.Dry.Exchange
		}
		for _, wet := range surface.Wet {
			q := v3FalloutWeatherWet{Node: wet.Node}
			if wet.LiquidSkinMK > 0 && wet.Closing.Column.LiquidKg > 0 {
				q.LiquidContactMK = &wet.LiquidSkinMK
			}
			if wet.IceSkinMK > 0 {
				q.IceSkinMK = &wet.IceSkinMK
			}
			if wet.Exchange.Captured {
				q.ActualExchange = &wet.Exchange
			}
			p.Wet = append(p.Wet, q)
		}
	}
	for _, face := range core.Air.Faces {
		for i, cell := range indices {
			if face.From == cell {
				horizontal[i].Sub(&horizontal[i], face.DryAirJ.BigInt())
			}
			if face.To == cell {
				horizontal[i].Add(&horizontal[i], face.DryAirJ.BigInt())
			}
		}
	}
	for i := range points {
		points[i].HorizontalDryAirJ = horizontal[i].String()
	}
	return points, nil
}

// Only the accepted ordinary vapor source is charged, matching the actual
// P phase law. Transferring pre-existing cloud never gets a new latent credit.
func v3FalloutLatentJ(kg, coefficient int64) string {
	return new(big.Int).Mul(big.NewInt(kg), big.NewInt(coefficient)).String()
}
