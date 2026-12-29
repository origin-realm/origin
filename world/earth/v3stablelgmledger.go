package earth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"os"

	"github.com/origin-realm/origin/world/earth/model"
)

type lgmOpeningLedger struct {
	Schema           string          `json:"schema"`
	EpochID          string          `json:"epoch_id"`
	ElapsedUS        string          `json:"t_us"`
	Calendar         string          `json:"calendar"`
	InitialStateSHA  string          `json:"initial_state_sha256"`
	BaseStateSHA     string          `json:"base_state_sha256"`
	InheritedBD0     string          `json:"inherited_b_d0_sha256"`
	PhysicalStateSHA string          `json:"physical_state_sha256"`
	NativeStateSHA   string          `json:"native_state_sha256"`
	Scope            string          `json:"inventory_scope"`
	Totals           lgmTotals       `json:"totals"`
	Cells            []lgmCellLedger `json:"cells"`
}

type lgmCellLedger struct {
	Cell                int         `json:"cell"`
	BareM2              int64       `json:"bare_m2"`
	GroundedM2          int64       `json:"grounded_m2"`
	ShelfM2             int64       `json:"shelf_m2"`
	CertifiedOpenM2     int64       `json:"certified_open_m2"`
	AirMK               int32       `json:"air_mk"`
	SolidsMK            int32       `json:"generated_solids_mk"`
	SeaMK               *int32      `json:"source_sea_mk"`
	SeaMKAppliedAreaM2  int64       `json:"sea_mk_applied_area_m2"`
	SeaMKAdjustedAreaM2 int64       `json:"sea_mk_adjusted_to_271350_area_m2"`
	SeaIceBearingAreaM2 int64       `json:"sea_ice_bearing_node_area_m2_not_concentration"`
	SeaIceCoverM2X900   int64       `json:"sea_ice_cover_m2_x900"`
	OpenWaterM2X900     int64       `json:"open_water_m2_x900"`
	Soil                lgmMass     `json:"soil_liquid"`
	SeaIce              lgmMass     `json:"sea_ice"`
	BareSnow            lgmMass     `json:"bare_snow"`
	GroundedSnow        lgmMass     `json:"grounded_snow"`
	ShelfSnow           lgmMass     `json:"shelf_snow"`
	FixedGrounded       lgmMass     `json:"fixed_grounded_ice"`
	SeaLiquidDeltaKg    int64       `json:"delta_sea_liquid_kg,string"`
	DynamicDeltaKg      string      `json:"delta_dynamic_water_kg"`
	Heat                lgmHeatRows `json:"heat"`
	heat                lgmHeat
}

type lgmMass struct {
	SourceKg        *int64 `json:"source_kg,string"`
	AcceptedKg      int64  `json:"accepted_kg,string"`
	UnrepresentedKg int64  `json:"unrepresented_kg,string"`
	OldKg           int64  `json:"old_kg,string"`
}

type lgmHeat struct {
	air, wetSource, wetCompatibility, seaCold, seaPhase, snowCold, snowPhase, fixedCold, fixedPhase big.Int
}

type lgmHeatRows struct {
	AirDeltaJ       string `json:"delta_air_sensible_j"`
	WetLiquidDeltaJ string `json:"delta_sea_liquid_sensible_j"`
	WetSourceJ      string `json:"source_delta_sea_liquid_sensible_j"`
	WetAdjustmentJ  string `json:"compatibility_delta_sea_liquid_sensible_j"`
	SeaIceColdJ     string `json:"sea_ice_sensible_j"`
	SeaIcePhaseJ    string `json:"sea_ice_phase_j"`
	SnowColdJ       string `json:"active_snow_sensible_j"`
	SnowPhaseJ      string `json:"active_snow_phase_j"`
	FixedIceColdJ   string `json:"fixed_grounded_ice_sensible_j"`
	FixedIcePhaseJ  string `json:"fixed_grounded_ice_phase_j"`
	DynamicDeltaJ   string `json:"delta_dynamic_enthalpy_j"`
	StaticJ         string `json:"fixed_grounded_ice_enthalpy_j"`
}

type lgmTotals struct {
	BaseWaterKg       string      `json:"base_dynamic_water_kg"`
	BaseHeatJ         string      `json:"base_dynamic_enthalpy_j"`
	DynamicWaterKg    string      `json:"dynamic_water_kg"`
	DynamicHeatJ      string      `json:"dynamic_enthalpy_j"`
	DynamicDeltaKg    string      `json:"delta_dynamic_water_kg"`
	FixedGroundedKg   string      `json:"fixed_grounded_ice_kg"`
	FixedGroundedJ    string      `json:"fixed_grounded_ice_enthalpy_j"`
	WaterWithStaticKg string      `json:"water_with_static_kg"`
	HeatWithStaticJ   string      `json:"enthalpy_with_static_j"`
	SeaIceCoverM2X900 string      `json:"sea_ice_cover_m2_x900"`
	OpenWaterM2X900   string      `json:"open_water_m2_x900"`
	Heat              lgmHeatRows `json:"heat"`
}

func lgmProjectMass(source *int64, old, capacity int64) lgmMass {
	out := lgmMass{SourceKg: source, AcceptedKg: old, OldKg: old}
	if source != nil {
		out.AcceptedKg = min(*source, capacity)
		out.UnrepresentedKg = *source - out.AcceptedKg
	}
	return out
}

func supportedSolidLimit(area int64) int64 {
	if area == 0 {
		return 0
	}
	return math.MaxInt64
}

func (a *lgmHeat) add(b *lgmHeat) {
	a.air.Add(&a.air, &b.air)
	a.wetSource.Add(&a.wetSource, &b.wetSource)
	a.wetCompatibility.Add(&a.wetCompatibility, &b.wetCompatibility)
	a.seaCold.Add(&a.seaCold, &b.seaCold)
	a.seaPhase.Add(&a.seaPhase, &b.seaPhase)
	a.snowCold.Add(&a.snowCold, &b.snowCold)
	a.snowPhase.Add(&a.snowPhase, &b.snowPhase)
	a.fixedCold.Add(&a.fixedCold, &b.fixedCold)
	a.fixedPhase.Add(&a.fixedPhase, &b.fixedPhase)
}

func (a *lgmHeat) report() lgmHeatRows {
	var dynamic, fixed, wetLiquid big.Int
	wetLiquid.Add(&a.wetSource, &a.wetCompatibility)
	dynamic.Add(&a.air, &wetLiquid).Add(&dynamic, &a.seaCold).Add(&dynamic, &a.seaPhase).Add(&dynamic, &a.snowCold).Add(&dynamic, &a.snowPhase)
	fixed.Add(&a.fixedCold, &a.fixedPhase)
	return lgmHeatRows{AirDeltaJ: a.air.String(), WetLiquidDeltaJ: wetLiquid.String(), WetSourceJ: a.wetSource.String(), WetAdjustmentJ: a.wetCompatibility.String(),
		SeaIceColdJ: a.seaCold.String(), SeaIcePhaseJ: a.seaPhase.String(), SnowColdJ: a.snowCold.String(), SnowPhaseJ: a.snowPhase.String(),
		FixedIceColdJ: a.fixedCold.String(), FixedIcePhaseJ: a.fixedPhase.String(), DynamicDeltaJ: dynamic.String(), StaticJ: fixed.String()}
}

func (s *lgmOpeningLedger) reconcile(base model.Budget) (model.Budget, error) {
	var deltaKg, fixedKg, cellDelta, iceCover, openWater, word big.Int
	var heat lgmHeat
	for i := range s.Cells {
		r := &s.Cells[i]
		if r.SeaLiquidDeltaKg != -r.SeaIce.AcceptedKg {
			return model.Budget{}, fmt.Errorf("earth LGM: cell %d sea ice was not paid by its mixed layer", i)
		}
		if r.SeaIceCoverM2X900+r.OpenWaterM2X900 != r.CertifiedOpenM2*900 {
			return model.Budget{}, fmt.Errorf("earth LGM: cell %d sea ice and open water do not cover the certified open wet support", i)
		}
		iceCover.Add(&iceCover, word.SetInt64(r.SeaIceCoverM2X900))
		openWater.Add(&openWater, word.SetInt64(r.OpenWaterM2X900))
		cellDelta.SetInt64(r.Soil.AcceptedKg - r.Soil.OldKg)
		for _, m := range []lgmMass{r.BareSnow, r.GroundedSnow, r.ShelfSnow} {
			cellDelta.Add(&cellDelta, word.SetInt64(m.AcceptedKg-m.OldKg))
		}
		r.DynamicDeltaKg, r.Heat = cellDelta.String(), r.heat.report()
		deltaKg.Add(&deltaKg, &cellDelta)
		fixedKg.Add(&fixedKg, word.SetInt64(r.FixedGrounded.AcceptedKg))
		heat.add(&r.heat)
	}
	t := lgmTotals{BaseWaterKg: base.Water.Closing, BaseHeatJ: base.Heat.Closing, DynamicDeltaKg: deltaKg.String(),
		FixedGroundedKg: fixedKg.String(), Heat: heat.report(), SeaIceCoverM2X900: iceCover.String(), OpenWaterM2X900: openWater.String()}
	t.FixedGroundedJ = t.Heat.StaticJ
	var err error
	if base.Water.Opening != base.Water.Closing || base.Heat.Opening != base.Heat.Closing {
		return model.Budget{}, fmt.Errorf("earth LGM: unsound B opening ledger")
	}
	t.DynamicWaterKg, err = lgmSum(t.BaseWaterKg, t.DynamicDeltaKg)
	if err != nil {
		return model.Budget{}, err
	}
	t.DynamicHeatJ, err = lgmSum(t.BaseHeatJ, t.Heat.DynamicDeltaJ)
	if err != nil {
		return model.Budget{}, err
	}
	t.WaterWithStaticKg, err = lgmSum(t.DynamicWaterKg, t.FixedGroundedKg)
	if err != nil {
		return model.Budget{}, err
	}
	t.HeatWithStaticJ, err = lgmSum(t.DynamicHeatJ, t.FixedGroundedJ)
	if err != nil {
		return model.Budget{}, err
	}
	s.Totals = t
	base.Water = model.Ledger{Opening: t.DynamicWaterKg, Closing: t.DynamicWaterKg, In: "0", Out: "0", Residual: "0"}
	base.Heat = model.Ledger{Opening: t.DynamicHeatJ, Closing: t.DynamicHeatJ, In: "0", Out: "0", Residual: "0"}
	base.Process = maps.Clone(base.Process)
	return base, nil
}

func lgmSum(a, b string) (string, error) {
	var left, right big.Int
	if _, ok := left.SetString(a, 10); !ok {
		return "", fmt.Errorf("earth LGM: malformed exact stock %q", a)
	}
	if _, ok := right.SetString(b, 10); !ok {
		return "", fmt.Errorf("earth LGM: malformed exact stock %q", b)
	}
	return left.Add(&left, &right).String(), nil
}

type lgmSealedOpening struct {
	body                    []byte
	digest, sourceSHA       string
	fixedGroundedKg, fixedJ string
}

func (s *lgmOpeningLedger) seal(openingSchema, source, state string) (*lgmSealedOpening, error) {
	switch openingSchema {
	case lgmOpeningSchemaV1:
		s.Schema = "origin.earth.lgm-opening-ledger/1"
	case lgmOpeningSchemaV2:
		s.Schema = "origin.earth.lgm-opening-ledger/2"
	default:
		return nil, fmt.Errorf("earth LGM: cannot seal ledger for D0 material schema %q", openingSchema)
	}
	s.EpochID, s.ElapsedUS, s.Calendar = lgmOpeningEpoch, "0", "365_day"
	s.Scope = "Dynamics settle separately; the fixed grounded reconstruction is a reference inventory with no melt or calving. It does not set sea level or withdraw water from the 50 m mixed layer. At D0 stock differences are authored initial conditions, not elapsed fluxes."
	s.InitialStateSHA, s.NativeStateSHA = source, state
	body, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return &lgmSealedOpening{body: body, digest: v2Digest(body), sourceSHA: source,
		fixedGroundedKg: s.Totals.FixedGroundedKg, fixedJ: s.Totals.FixedGroundedJ}, nil
}

func (s *lgmSealedOpening) verifyFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("earth LGM: missing D0 ledger: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(s.body)) {
		return fmt.Errorf("earth LGM: archived D0 ledger does not match the reconstructed ledger")
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, s.body) {
		return fmt.Errorf("earth LGM: archived D0 ledger does not match the reconstructed ledger")
	}
	return nil
}

func (s *lgmSealedOpening) annotate(budget *model.Budget) error {
	water, err := lgmSum(budget.Water.Closing, s.fixedGroundedKg)
	if err != nil {
		return err
	}
	heat, err := lgmSum(budget.Heat.Closing, s.fixedJ)
	if err != nil {
		return err
	}
	if budget.Process == nil {
		budget.Process = make(map[string]string, 6)
	}
	budget.Process["opening.lgm_initial_state_sha256"] = s.sourceSHA
	budget.Process["opening.lgm_ledger_sha256"] = s.digest
	budget.Process["opening.lgm_fixed_grounded_ice_kg"] = s.fixedGroundedKg
	budget.Process["opening.lgm_fixed_grounded_ice_enthalpy_j"] = s.fixedJ
	budget.Process["inventory.lgm_total_water_kg"] = water
	budget.Process["inventory.lgm_total_enthalpy_j"] = heat
	return nil
}
