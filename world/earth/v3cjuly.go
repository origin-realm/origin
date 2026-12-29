package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water"
)

type v3CJulyCell struct {
	Weather                  v3CWaterCell             `json:"weather_and_cloud"`
	AirOpening               model.Energy             `json:"air_opening"`
	AirAfterLocalEvaporation model.Energy             `json:"air_after_local_evaporation"`
	AirAfterTransport        model.Energy             `json:"air_after_transport"`
	AirBeforeCloud           model.Energy             `json:"air_before_cloud"`
	AirClosing               model.Energy             `json:"air_closing"`
	HorizontalDryAirJ        string                   `json:"horizontal_dry_air_j"`
	HorizontalVaporKg        string                   `json:"horizontal_vapor_kg"`
	RadiativeBands           heat.V3RadiationTerms    `json:"radiative_bands"`
	DrySurfaceIntoAir        *heat.DryExchangeTermsV3 `json:"dry_surface_into_air"`
	LandMK                   *int32                   `json:"land_mk"`
	FixedIceMK               *int32                   `json:"fixed_ice_mk"`
	BareSnowOpening          water.IceSupportParcel   `json:"bare_snow_opening"`
	BareSnowClosing          water.IceSupportParcel   `json:"bare_snow_closing"`
	BareSnowEvap             water.IceSupportParcel   `json:"bare_snow_evap"`
	BareSnowMelt             water.IceSupportParcel   `json:"bare_snow_melt"`
	BareDeposit              v3.BareDeposition        `json:"bare_deposits"`
	Fixed                    []v3CJulyFixed           `json:"fixed_supports"`
	Wet                      []v3CJulyWet             `json:"wet_supports"`
}

type v3CJulyFixed struct {
	ID          int                      `json:"support_id"`
	Kind        water.IceSupportKind     `json:"kind"`
	AreaM2      int64                    `json:"area_m2,string"`
	OpeningSnow water.IceSupportParcel   `json:"opening_snow"`
	Actual      water.IceSupportResultV3 `json:"actual"`
}

type v3CJulyWet struct {
	Node            int                      `json:"node"`
	Class           wetstep.SupportClass     `json:"class"`
	AreaM2          int64                    `json:"area_m2,string"`
	Opening         wetstep.NodeStock        `json:"opening"`
	Closing         wetstep.NodeStock        `json:"closing"`
	Local           heat.WetSurfaceReceiptV3 `json:"actual_local_surface_exchange"`
	ClosingLiquidMK *int32                   `json:"closing_liquid_mixed_layer_mk"`
}

func captureV3CJuly(weather []v3CWaterCell, before cloudc.State, result cloudc.DayResult, fixed []water.IceSupport, wet []wetstep.Support) ([]v3CJulyCell, error) {
	step := result.Trace.CoreResult
	tr := step.Trace
	indices := [...]int{1601, 1671, 1823, 2198}
	samples := make([]v3CJulyCell, len(indices))
	positions := make(map[int]int, len(indices))
	for n, i := range indices {
		positions[i] = n
		dry := tr.Prepared.Surface[i].Dry
		land := tr.FinalTemperature[i]
		snow := tr.FinalDry.Water[i]
		entry := v3CJulyCell{Weather: weather[i], AirOpening: before.Core.Dry[i].Heat.Air, AirAfterLocalEvaporation: tr.Prepared.Dry[i].Heat.Air,
			AirAfterTransport: tr.Air.Air[i], AirBeforeCloud: step.State.Dry[i].Heat.Air, AirClosing: result.State.Core.Dry[i].Heat.Air,
			RadiativeBands: dry.Bands, BareSnowOpening: before.Core.Dry[i].Water.Snow, BareSnowClosing: result.State.Core.Dry[i].Water.Snow,
			BareSnowEvap: tr.Prepared.DryEvap[i].SnowSublimated, BareSnowMelt: snow.Melted, BareDeposit: tr.FinalDry.BareDeposits[i]}
		if dry.Exchange.Captured {
			terms := dry.Exchange
			entry.DrySurfaceIntoAir = &terms
		}
		if land.LandMK > 0 {
			entry.LandMK = &land.LandMK
		}
		if land.IceMK > 0 {
			entry.FixedIceMK = &land.IceMK
		}
		for _, local := range tr.Prepared.Surface[i].Wet {
			if local.Node < 0 || local.Node >= len(wet) || wet[local.Node].Cell != i {
				return nil, fmt.Errorf("July wet evidence mismatches the source of cell %d", i)
			}
			support := wet[local.Node]
			closing := result.State.Core.Wet.Nodes[local.Node]
			row := v3CJulyWet{Node: local.Node, Class: support.Class, AreaM2: support.AreaM2,
				Opening: before.Core.Wet.Nodes[local.Node], Closing: closing, Local: local}
			if closing.Column.LiquidKg > 0 {
				mk, err := freesurface.SeaTemperatureMK(closing.Column.LiquidKg, closing.Column.LiquidSensibleJ)
				if err != nil {
					return nil, err
				}
				row.ClosingLiquidMK = &mk
			}
			entry.Wet = append(entry.Wet, row)
		}
		samples[n] = entry
	}
	for i, support := range fixed {
		if n, ok := positions[support.Cell]; ok {
			samples[n].Fixed = append(samples[n].Fixed, v3CJulyFixed{support.ID, support.Kind, support.AreaM2, before.Core.Ice[i].Snow, tr.Ice[i]})
		}
	}
	var dry, vapor [len(indices)]big.Int
	var kg big.Int
	for _, face := range tr.Air.Faces {
		from, useFrom := positions[face.From]
		to, useTo := positions[face.To]
		if !useFrom && !useTo {
			continue
		}
		j := face.DryAirJ.BigInt()
		kg.SetInt64(face.VaporKg)
		if useFrom {
			dry[from].Sub(&dry[from], j)
			vapor[from].Sub(&vapor[from], &kg)
		}
		if useTo {
			dry[to].Add(&dry[to], j)
			vapor[to].Add(&vapor[to], &kg)
		}
	}
	for i := range samples {
		samples[i].HorizontalDryAirJ = dry[i].String()
		samples[i].HorizontalVaporKg = vapor[i].String()
	}
	return samples, nil
}
