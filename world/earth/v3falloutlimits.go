package earth

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	nextgate "github.com/origin-realm/origin/world/earth/stability/next"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

// V3FalloutLimitsDay is a bounded post-ACK projection, not authority to
// condense cloud, change H or treat a geometrically unknown column as dry.
type V3FalloutLimitsDay struct {
	Day                int                     `json:"day"`
	StateSHA256        string                  `json:"state_sha256"`
	Anchor             chronos.PrefixAnchor    `json:"anchor"`
	WorldHash          string                  `json:"world_hash"`
	RunID              string                  `json:"run_id"`
	InputSHA           string                  `json:"input_sha256"`
	PhysicsSHA         string                  `json:"physics_parameters_sha256"`
	Cells              int                     `json:"cells"`
	Excess             v3FalloutLimitsCategory `json:"supersaturated"`
	ReEvap             v3FalloutLimitsCategory `json:"reevaporation_limited"`
	NoCapacity         v3FalloutLimitsCategory `json:"capacity_unavailable"`
	NoWindow           v3FalloutLimitsCategory `json:"heat_window_unavailable"`
	Weather            []v3FalloutWeatherPoint `json:"selected_weather,omitempty"`
	WeatherUnavailable string                  `json:"selected_weather_unavailable,omitempty"`
	Stable             *v3StableObservation    `json:"stable_observation,omitempty"`
	StableUnavailable  string                  `json:"stable_observation_unavailable,omitempty"`
	StabilityYear      *nextgate.Report        `json:"stability_year_end,omitempty"`
	StabilityProof     *V3StableProof          `json:"stability_proof,omitempty"`
	WindowUnavailable  string                  `json:"stability_window_unavailable,omitempty"`
}

type v3FalloutLimitsCategory struct {
	Count int                  `json:"count"`
	First *v3FalloutLimitPoint `json:"first,omitempty"`
	Peak  *v3FalloutLimitPoint `json:"peak,omitempty"`
}

type v3FalloutLimitPoint struct {
	Cell                int                `json:"cell"`
	AreaM2              int64              `json:"area_m2"`
	UnresolvedKg        int64              `json:"unresolved_kg"`
	VaporKg             int64              `json:"vapor_kg"`
	CapacityKg          *int64             `json:"capacity_kg"`
	Cause               string             `json:"cause"`
	WindowAvailable     bool               `json:"window_available"`
	WindowWitnessReason string             `json:"window_witness_reason,omitempty"`
	RemainingWarmingJ   string             `json:"remaining_warming_j"`
	RemainingCoolingJ   string             `json:"remaining_cooling_j"`
	BeforeAir           model.Energy       `json:"pre_adjustment_air"`
	FinalAir            model.Energy       `json:"final_air"`
	LowerAir            *model.Energy      `json:"window_lower_air"`
	UpperAir            *model.Energy      `json:"window_upper_air"`
	ActualPhase         cloud.PhaseReceipt `json:"actual_cloud_phase"`
}

func captureV3FalloutLimits(grid model.Grid, result cloudfallout.DayResult, receipt model.DayReceipt) (V3FalloutLimitsDay, error) {
	n := len(grid.Cells)
	if len(result.Trace.Cells) != n || len(result.State.Core.Dry) != n {
		return V3FalloutLimitsDay{}, fmt.Errorf("earth V3 fallout: incomplete true atmospheric limit trace")
	}
	limits := V3FalloutLimitsDay{Day: receipt.Day, StateSHA256: receipt.StateSHA256, Cells: n}
	for i, row := range result.Trace.Cells {
		cell := grid.Cells[i]
		final := row.Final
		closed := result.State.Core.Dry[i]
		if row.WindowWitness.Cell != i || final.State.VaporKg != closed.VaporKg || final.State.Sensible != closed.Heat.Air {
			return V3FalloutLimitsDay{}, fmt.Errorf("earth V3 fallout: actual atmospheric limit trace belongs to another column at %d", i)
		}
		kg := final.UnresolvedSupersaturationKg
		if final.CapacityAvailable {
			kg = max(kg, closed.VaporKg-final.FinalCapacityKg)
		}
		if kg <= 0 && final.UnresolvedReEvaporationKg <= 0 && final.CapacityAvailable && row.WindowWitness.Available {
			continue
		}
		warm, err := model.WideJFromEnergy(row.RemainingWindow.Warming, cell.AreaM2)
		if err != nil {
			return V3FalloutLimitsDay{}, err
		}
		cool, err := model.WideJFromEnergy(row.RemainingWindow.Cooling, cell.AreaM2)
		if err != nil {
			return V3FalloutLimitsDay{}, err
		}
		if cell.AreaM2 <= 0 || warm.High < 0 || cool.High < 0 {
			return V3FalloutLimitsDay{}, fmt.Errorf("earth V3 fallout: invalid recorded H window at cell %d", i)
		}
		point := v3FalloutLimitPoint{Cell: i, AreaM2: cell.AreaM2, VaporKg: closed.VaporKg,
			WindowAvailable: row.WindowWitness.Available, WindowWitnessReason: row.WindowWitness.UnavailableReason,
			RemainingWarmingJ: warm.BigInt().String(), RemainingCoolingJ: cool.BigInt().String(),
			BeforeAir: row.OrdinaryAir, FinalAir: closed.Heat.Air, ActualPhase: final.Phase}
		if row.WindowWitness.Available {
			lower, upper := row.WindowWitness.LowerAirH, row.WindowWitness.UpperAirH
			point.LowerAir, point.UpperAir = &lower, &upper
		}
		if final.CapacityAvailable {
			capacity := final.FinalCapacityKg
			point.CapacityKg = &capacity
		} else {
			limits.NoCapacity.add(point, 0, "capacity_profile_has_no_value")
		}
		if !row.WindowWitness.Available {
			limits.NoWindow.add(point, 0, "no_authorized_heat_window")
		}
		if kg > 0 {
			limits.Excess.add(point, kg, v3FalloutLimitCause(row, warm, model.VaporizationJPerKg))
		}
		if final.UnresolvedReEvaporationKg > 0 {
			latent := model.VaporizationJPerKg
			if final.State.LiquidCloudKg == 0 && final.State.IceCloudKg > 0 {
				latent += model.FusionJPerKg
			}
			limits.ReEvap.add(point, final.UnresolvedReEvaporationKg, v3FalloutLimitCause(row, cool, latent))
		}
	}
	return limits, nil
}

func v3FalloutLimitCause(row cloudfallout.PostCellTrace, remaining model.WideJ, minimumJ int64) string {
	if !row.WindowWitness.Available {
		return "no_authorized_heat_window"
	}
	if !row.Final.CapacityAvailable {
		return "capacity_profile_has_no_value"
	}
	if remaining.High == 0 && remaining.Low < uint64(minimumJ) {
		return "remaining_heat_below_one_whole_kg"
	}
	// The trace does not enumerate a cause for every phase threshold. The
	// actual H and phase are retained above; don't turn a hypothesis into a cause.
	return "unresolved_cause_unproven"
}

func (c *v3FalloutLimitsCategory) add(point v3FalloutLimitPoint, kg int64, cause string) {
	c.Count++
	point.UnresolvedKg, point.Cause = kg, cause
	if c.First == nil {
		c.First = &point
	}
	if c.Peak == nil || kg > c.Peak.UnresolvedKg {
		c.Peak = &point
	}
}
