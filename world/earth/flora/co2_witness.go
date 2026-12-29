package flora

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

// CO2DayInput is the plant call captured from one native, semantically
// replayed V3 day. Water is the accepted, post-phase soil stock and its real
// capacity. SurfaceSWMilliWPerM2 is incident shortwave, not net or absorbed SW.
// Observed must be the plant result of that call, not from a different cell
// or an independently synthesized baseline.
type CO2DayInput struct {
	Cell                 model.Cell
	Temperature          model.Temperatures
	SurfaceSWMilliWPerM2 int32
	Water                model.WaterDay
	Before               model.FloraState
	Observed             model.FloraDay
	CO2MilliPPM          int32
}

type CO2Case string

const (
	CO2Responsive CO2Case = "responsive"
	CO2NoBareLand CO2Case = "no-ice-free-land"
	CO2NoLight    CO2Case = "no-incident-shortwave"
	CO2ColdLand   CO2Case = "land-too-cold-for-fixation"
	CO2HeatStress CO2Case = "land-too-hot-for-fixation"
	CO2DrySoil    CO2Case = "no-resolved-available-soil-water"
	CO2NoCanopy   CO2Case = "no-living-canopy"
	CO2Unresolved CO2Case = "zero-delta-with-no-blocking-input"
)

// CO2Delta is the alternative minus the observed outcome, in whole-cell kg C.
// Turnover is not an atmospheric flux. A response is not necessarily a net
// carbon gain equal to assimilation, because construction respiration changes.
type CO2Delta struct {
	LiveKgC                   int64 `json:"live_kg_c"`
	DetritusKgC               int64 `json:"detritus_kg_c"`
	AssimilationKgC           int64 `json:"assimilation_kg_c"`
	TurnoverKgC               int64 `json:"turnover_kg_c"`
	AutotrophicRespirationKgC int64 `json:"autotrophic_respiration_kg_c"`
	DetritusRespirationKgC    int64 `json:"detritus_respiration_kg_c"`
	RespirationKgC            int64 `json:"respiration_kg_c"`
}

// CO2Witness describes only a one-cell, one-day comparison. Its host must
// bind it to the position, preceding and current state digests, run/source/
// physics identity and the verified native ACK. The alternative is never a
// state update, world receipt or observation of PI climate.
type CO2Witness struct {
	Case                   CO2Case          `json:"case"`
	ObservedCO2MilliPPM    int32            `json:"observed_co2_milli_ppm"`
	AlternativeCO2MilliPPM int32            `json:"alternative_co2_milli_ppm"`
	BareLandAreaM2         int64            `json:"bare_land_area_m2"`
	LandMK                 int32            `json:"land_mk"`
	SurfaceSWMilliWPerM2   int32            `json:"surface_sw_milli_w_per_m2"`
	SoilLiquidKg           int64            `json:"soil_liquid_kg"`
	SoilCapacityKg         int64            `json:"soil_capacity_kg"`
	Before                 model.FloraState `json:"before"`
	Observed               model.FloraDay   `json:"observed"`
	Alternative            model.FloraDay   `json:"alternative"`
	Delta                  CO2Delta         `json:"delta"`
}

// CompareV2CO2 calls the same plant operator that the V3 clock calls, first
// checking its entire result against the observed state and flux. The second
// invocation varies only concentration. Call this only in the post-ACK or
// private replay diagnostic, never to choose what day gets committed.
func CompareV2CO2(input CO2DayInput, alternativeCO2MilliPPM int32) (CO2Witness, error) {
	if !input.Cell.JointKnown {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness requires the joint land area")
	}
	if alternativeCO2MilliPPM == input.CO2MilliPPM {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness concentrations must differ")
	}
	bareArea, err := iceFreeAreaM2(input.Cell)
	if err != nil {
		return CO2Witness{}, err
	}
	if bareArea > 0 && input.Water.LandCapacityKg <= 0 {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness has no positive soil bucket capacity on ice-free land")
	}
	step := func(co2 int32) (model.FloraDay, error) {
		return StepV2(input.Cell, input.Temperature, input.SurfaceSWMilliWPerM2, input.Water, input.Before, co2)
	}
	observed, err := step(input.CO2MilliPPM)
	if err != nil {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness baseline: %w", err)
	}
	if observed != input.Observed {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness replay does not match the observed plant state and flux")
	}
	alternative, err := step(alternativeCO2MilliPPM)
	if err != nil {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness alternative: %w", err)
	}
	delta := CO2Delta{
		LiveKgC:                   alternative.State.LiveKgC - observed.State.LiveKgC,
		DetritusKgC:               alternative.State.DetritusKgC - observed.State.DetritusKgC,
		AssimilationKgC:           alternative.Flux.AssimilationKgC - observed.Flux.AssimilationKgC,
		TurnoverKgC:               alternative.Flux.TurnoverKgC - observed.Flux.TurnoverKgC,
		AutotrophicRespirationKgC: alternative.Flux.AutotrophicRespirationKgC - observed.Flux.AutotrophicRespirationKgC,
		DetritusRespirationKgC:    alternative.Flux.DetritusRespirationKgC - observed.Flux.DetritusRespirationKgC,
		RespirationKgC:            alternative.Flux.RespirationKgC - observed.Flux.RespirationKgC,
	}
	which := co2Case(input, bareArea, delta.AssimilationKgC)
	if which != CO2Responsive && which != CO2Unresolved && (delta != (CO2Delta{}) || observed.Flux.AssimilationKgC != 0) {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness %s contradicts a blocked-input control", which)
	}
	if which == CO2Responsive && (alternativeCO2MilliPPM > input.CO2MilliPPM) != (delta.AssimilationKgC > 0) {
		return CO2Witness{}, fmt.Errorf("flora CO2 witness assimilation changes against the direction of the concentration perturbation")
	}
	return CO2Witness{
		Case:                which,
		ObservedCO2MilliPPM: input.CO2MilliPPM, AlternativeCO2MilliPPM: alternativeCO2MilliPPM,
		BareLandAreaM2: bareArea, LandMK: input.Temperature.LandMK, SurfaceSWMilliWPerM2: input.SurfaceSWMilliWPerM2,
		SoilLiquidKg: input.Water.State.LandLiquidKg, SoilCapacityKg: input.Water.LandCapacityKg,
		Before: input.Before, Observed: observed, Alternative: alternative, Delta: delta,
	}, nil
}

func co2Case(input CO2DayInput, bareArea, assimilationDelta int64) CO2Case {
	switch {
	case bareArea == 0:
		return CO2NoBareLand
	case input.Before.LiveKgC == 0:
		return CO2NoCanopy
	case input.SurfaceSWMilliWPerM2 == 0:
		return CO2NoLight
	case input.Temperature.LandMK <= minGrowthMK:
		return CO2ColdLand
	case input.Temperature.LandMK >= maxGrowthMK:
		return CO2HeatStress
	case fractionPPM(input.Water.State.LandLiquidKg, input.Water.LandCapacityKg) == 0:
		return CO2DrySoil
	case assimilationDelta != 0:
		return CO2Responsive
	default:
		// A zero below compensation or the whole-kg resolution is not
		// positive evidence and does not substitute for a blocked-input case.
		return CO2Unresolved
	}
}
