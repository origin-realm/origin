package v2

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

// Options supplies one pinned implementation for each physical operator. The
// callbacks operate on owned transient arrays; none may write journals, choose
// a different model from a local path, or mutate the caller's opening state.
// There are no implicit V1 or disabled-transport fallbacks.
type Options struct {
	// Surface is the paired actual-evaporation/skin/phase operator. Its
	// returned Prepare latent is applied once; phase escrow must not be
	// embedded in the transferable sea sensible stock. Production profiles
	// that require this physics set RequireSurface even before ice appears.
	Surface        func(model.Cell, model.Forcing, model.V2Drivers, model.V2CellState) (model.HeatDay, model.WaterV2Prepared, error)
	RequireSurface bool
	Radiate        func(model.Cell, model.Forcing, model.V2Drivers, model.V2CellState) (model.HeatDay, error)
	Diagnose       func(model.Cell, model.HeatState) (model.Temperatures, model.WaterHeatBounds, error)
	Prepare        func(model.Cell, model.Forcing, model.Temperatures, model.V2CellState, model.WaterHeatBounds) (model.WaterV2Prepared, error)
	Air            func([]model.Energy, []int64) (model.AirTransfer, error)
	Sea            func([]model.Energy, []int64) (model.SeaTransfer, error)
	WaterParams    func(int, model.Cell, model.HeatState, model.V2Drivers, model.V2IceState) (model.V2WaterParams, error)
	Settle         func(model.Cell, model.Temperatures, model.WaterHeatBounds, model.WaterV2Prepared, int64, model.V2WaterParams) (model.WaterV2Result, error)
	Flora          func(model.Cell, model.Temperatures, int32, model.WaterDay, model.FloraState, int32) (model.FloraDay, error)

	// RouteSolids owns the physical calving/iceberg transfer, including its
	// exact energy inventory and destination evidence. Nil is permitted only
	// if no cell emitted solid mass. It receives only this day's private state.
	RouteSolids func(model.Grid, []model.V2CellState, []model.V2CellTrace) error
	Audit       func(model.Grid, []model.V2CellState, []model.V2CellState, []model.Forcing, []model.V2CellTrace, []model.FaceTransfer, []model.SeaFaceTransfer) (model.Budget, error)
}

// DayResult is a private candidate day, not an acknowledgment or publication.
// A native host may consume its trace for stability only after the same state
// and budget have been durably settled by the one ManagedRun.
type DayResult struct {
	State    []model.V2CellState
	Budget   model.Budget
	Trace    []model.V2CellTrace
	AirFaces []model.FaceTransfer
	SeaFaces []model.SeaFaceTransfer
}

// Compute preserves the compact caller interface; it performs the same exact
// operators and audit as ComputeDetailed but does not retain the returned trace.
func Compute(layout model.Grid, old []model.V2CellState, forcing []model.Forcing, environment []model.V2Drivers, options Options) ([]model.V2CellState, model.Budget, error) {
	result, err := ComputeDetailed(layout, old, forcing, environment, options)
	if err != nil {
		return nil, model.Budget{}, err
	}
	return result.State, result.Budget, nil
}

// ComputeDetailed advances exactly one globally synchronized day. It writes
// nothing and publishes no evidence. On any error it returns no partial result;
// old is left unchanged.
func ComputeDetailed(layout model.Grid, old []model.V2CellState, forcing []model.Forcing, environment []model.V2Drivers, options Options) (DayResult, error) {
	if err := validateInputs(layout, old, forcing, environment, options); err != nil {
		return DayResult{}, err
	}
	count := len(old)
	trace := make([]model.V2CellTrace, count)
	emittedHeat := make([]model.HeatState, count)
	air := make([]model.Energy, count)
	vapor := make([]int64, count)
	sea := make([]model.Energy, count)
	liquid := make([]int64, count)

	for index, cell := range layout.Cells {
		radiated, prepared, err := localSurface(cell, forcing[index], environment[index], old[index], options)
		if err != nil {
			return DayResult{}, cellError(index, "local surface", err)
		}
		if err := validateHeat(radiated.State, cell.AreaM2); err != nil {
			return DayResult{}, cellError(index, "surface heat", err)
		}
		if err := validateWater(prepared.Day.State); err != nil {
			return DayResult{}, cellError(index, "evaporation result", err)
		}
		emittedHeat[index], err = addHeat(radiated.State, prepared.Day.Latent, cell.AreaM2)
		if err != nil {
			return DayResult{}, cellError(index, "evaporation heat", err)
		}
		trace[index] = model.V2CellTrace{Radiated: radiated, Emitted: prepared, CalvingTo: -1, LandCalvingTo: -1, ShelfCalvingTo: -1}
		air[index], sea[index] = emittedHeat[index].Air, emittedHeat[index].Sea
		vapor[index], liquid[index] = prepared.Day.State.VaporKg, prepared.Day.State.OceanLiquidKg
	}

	atmosphere, err := options.Air(air, vapor)
	if err != nil {
		return DayResult{}, fmt.Errorf("earth v2: atmosphere transfer: %w", err)
	}
	if len(atmosphere.Air) != count || len(atmosphere.VaporKg) != count || atmosphere.Substeps < 1 {
		return DayResult{}, fmt.Errorf("earth v2: atmosphere transfer returned an incomplete grid or no substep")
	}
	ocean, err := options.Sea(sea, liquid)
	if err != nil {
		return DayResult{}, fmt.Errorf("earth v2: ocean transfer: %w", err)
	}
	if len(ocean.Sea) != count || len(ocean.LiquidKg) != count || ocean.Substeps < 1 {
		return DayResult{}, fmt.Errorf("earth v2: ocean transfer returned an incomplete grid or no substep")
	}

	candidate := make([]model.V2CellState, count)
	for index, cell := range layout.Cells {
		if atmosphere.VaporKg[index] < 0 || ocean.LiquidKg[index] < 0 {
			return DayResult{}, fmt.Errorf("earth v2: cell %d transport produced negative water", index)
		}
		transported := emittedHeat[index]
		transported.Air, transported.Sea = atmosphere.Air[index], ocean.Sea[index]
		if err := validateHeat(transported, cell.AreaM2); err != nil {
			return DayResult{}, cellError(index, "transport heat", err)
		}
		prepared := trace[index].Emitted
		// Sea transport sees actual evaporation-cooled heat. Settle returns
		// the full day's latent heat, so temporarily remove Prepare's debit
		// before asking for its bounds; Settle itself deducts that debit once.
		base, err := subtractHeat(transported, prepared.Day.Latent, cell.AreaM2)
		if err != nil {
			return DayResult{}, cellError(index, "settlement base", err)
		}
		temperature, bounds, err := options.Diagnose(cell, base)
		if err != nil {
			return DayResult{}, cellError(index, "post-transport diagnosis", err)
		}
		if prepared.MarineHandled {
			// This bookkeeping base reverses the already-paid debit so
			// Settle can return one whole-day latent ledger. Its virtual sea
			// temperature is not the transported sea that determines dew.
			transportTemperature, _, err := options.Diagnose(cell, transported)
			if err != nil {
				return DayResult{}, cellError(index, "transported sea temperature", err)
			}
			temperature.SeaMK = transportTemperature.SeaMK
		}
		// Keep Emitted unchanged in the trace so the auditor can observe
		// actual sea liquid transport independently of the local water law.
		prepared.Day.State.OceanLiquidKg = ocean.LiquidKg[index]
		trace[index].SettlementTemp = temperature
		params, err := options.WaterParams(index, cell, base, environment[index], prepared.Ice)
		if err != nil {
			return DayResult{}, cellError(index, "water parameters", err)
		}
		if params.DayOfYear != 0 && params.DayOfYear != environment[index].DayOfYear {
			return DayResult{}, fmt.Errorf("earth v2: cell %d water parameters changed the common day", index)
		}
		params.DayOfYear = environment[index].DayOfYear
		if params.IcebergMelt.Jm2 < 0 || params.IcebergMelt.RemJ < 0 || params.IcebergMelt.RemJ >= cell.AreaM2 {
			return DayResult{}, fmt.Errorf("earth v2: cell %d has a negative or noncanonical iceberg heat grant", index)
		}
		trace[index].WaterParams = params
		settled, err := options.Settle(cell, temperature, bounds, prepared, atmosphere.VaporKg[index], params)
		if err != nil {
			return DayResult{}, cellError(index, "water settlement", err)
		}
		if err := validateWater(settled.Day.State); err != nil {
			return DayResult{}, cellError(index, "water settlement result", err)
		}
		if settled.Day.Flux.ImportVaporKg != 0 || settled.Day.Flux.ExportVaporKg != 0 {
			return DayResult{}, fmt.Errorf("earth v2: cell %d used an external water boundary", index)
		}
		heat, err := addHeat(base, settled.Day.Latent, cell.AreaM2)
		if err != nil {
			return DayResult{}, cellError(index, "settled heat", err)
		}
		candidate[index] = model.V2CellState{Physical: model.CellState{Heat: heat, Water: settled.Day.State, Flora: old[index].Physical.Flora}, Ice: settled.Ice}
		trace[index].AirAfter, trace[index].VaporAfterKg = atmosphere.Air[index], atmosphere.VaporKg[index]
		trace[index].SeaAfter, trace[index].SeaLiquidAfterKg = ocean.Sea[index], ocean.LiquidKg[index]
		trace[index].Settled = settled
	}
	if err := routeRunoff(layout, candidate, trace); err != nil {
		return DayResult{}, err
	}
	if err := routeSolids(layout, candidate, trace, options.RouteSolids); err != nil {
		return DayResult{}, err
	}

	for index, cell := range layout.Cells {
		if err := validateHeat(candidate[index].Physical.Heat, cell.AreaM2); err != nil {
			return DayResult{}, cellError(index, "routed heat", err)
		}
		if err := validateIce(candidate[index].Ice, candidate[index].Physical.Water, cell.AreaM2); err != nil {
			return DayResult{}, cellError(index, "routed cryosphere", err)
		}
		if err := validateWater(candidate[index].Physical.Water); err != nil {
			return DayResult{}, cellError(index, "routed water", err)
		}
		temperature, _, err := options.Diagnose(cell, candidate[index].Physical.Heat)
		if err != nil {
			return DayResult{}, cellError(index, "final diagnosis", err)
		}
		water := trace[index].Settled.Day
		water.State = candidate[index].Physical.Water
		plants, err := options.Flora(cell, temperature, trace[index].Radiated.SurfaceSWMilliWPerM2, water, old[index].Physical.Flora, environment[index].CO2MilliPPM)
		if err != nil {
			return DayResult{}, cellError(index, "plants", err)
		}
		if plants.State.LiveKgC < 0 || plants.State.DetritusKgC < 0 {
			return DayResult{}, fmt.Errorf("earth v2: cell %d plants produced a negative stock", index)
		}
		candidate[index].Physical.Flora = plants.State
		trace[index].Flora, trace[index].Temperature = plants, temperature
	}
	budget, err := options.Audit(layout, old, candidate, forcing, trace, atmosphere.Faces, ocean.Faces)
	if err != nil {
		return DayResult{}, fmt.Errorf("earth v2: independent daily audit: %w", err)
	}
	if budget.Water.Residual != "0" || budget.Heat.Residual != "0" || budget.Flora.Residual != "0" {
		return DayResult{}, fmt.Errorf("earth v2: independent daily audit did not close all three ledgers")
	}
	budget.Process = maps.Clone(budget.Process)
	return DayResult{
		State: candidate, Budget: budget, Trace: trace,
		AirFaces: slices.Clone(atmosphere.Faces), SeaFaces: slices.Clone(ocean.Faces),
	}, nil
}

func localSurface(cell model.Cell, forcing model.Forcing, driver model.V2Drivers, prior model.V2CellState, options Options) (model.HeatDay, model.WaterV2Prepared, error) {
	if options.Surface != nil {
		return options.Surface(cell, forcing, driver, prior)
	}
	radiated, err := options.Radiate(cell, forcing, driver, prior)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	if err := validateHeat(radiated.State, cell.AreaM2); err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	temperature, bounds, err := options.Diagnose(cell, radiated.State)
	if err != nil {
		return model.HeatDay{}, model.WaterV2Prepared{}, err
	}
	radiated.Temp, radiated.Bounds = temperature, bounds
	prepared, err := options.Prepare(cell, forcing, temperature, prior, bounds)
	return radiated, prepared, err
}

func validateInputs(layout model.Grid, old []model.V2CellState, forcing []model.Forcing, environment []model.V2Drivers, options Options) error {
	count := len(layout.Cells)
	if layout.Rows <= 0 || layout.Cols <= 0 || count == 0 || count/layout.Rows != layout.Cols || count%layout.Rows != 0 || len(old) != count || len(forcing) != count || len(environment) != count {
		return fmt.Errorf("earth v2: one complete grid, opening state, forcing and environment are required")
	}
	if options.Diagnose == nil || options.Air == nil || options.Sea == nil || options.WaterParams == nil || options.Settle == nil || options.Flora == nil || options.Audit == nil {
		return fmt.Errorf("earth v2: every physical operator and the independent auditor must be explicitly supplied")
	}
	if options.Surface == nil && (options.RequireSurface || options.Radiate == nil || options.Prepare == nil) {
		return fmt.Errorf("earth v2: the required paired surface operator was not supplied")
	}
	day := environment[0].DayOfYear
	for index, cell := range layout.Cells {
		if cell.AreaM2 <= 0 || environment[index].DayOfYear != day || day < 1 || day > 365 || environment[index].CO2MilliPPM <= 0 {
			return fmt.Errorf("earth v2: cell %d has invalid geometry, day or carbon-dioxide forcing", index)
		}
		if options.Surface == nil && old[index].Physical.Water.SeaIceKg != 0 {
			return fmt.Errorf("earth v2: cell %d has marine ice without a paired surface operator", index)
		}
		if err := validateHeat(old[index].Physical.Heat, cell.AreaM2); err != nil {
			return cellError(index, "opening heat", err)
		}
		if err := validateWater(old[index].Physical.Water); err != nil {
			return cellError(index, "opening water", err)
		}
		if err := validateIce(old[index].Ice, old[index].Physical.Water, cell.AreaM2); err != nil {
			return cellError(index, "opening cryosphere", err)
		}
		if old[index].Physical.Flora.LiveKgC < 0 || old[index].Physical.Flora.DetritusKgC < 0 {
			return fmt.Errorf("earth v2: cell %d has negative opening vegetation", index)
		}
	}
	return nil
}

func validateHeat(heat model.HeatState, area int64) error {
	for _, energy := range [...]model.Energy{heat.Air, heat.Land, heat.Ice, heat.Sea} {
		if energy.RemJ < 0 || energy.RemJ >= area {
			return fmt.Errorf("noncanonical whole-cell heat remainder")
		}
	}
	return nil
}

func validateWater(water model.WaterState) error {
	for _, mass := range [...]int64{water.VaporKg, water.SnowKg, water.NonLandSnowKg, water.LandLiquidKg, water.OceanLiquidKg, water.SeaIceKg} {
		if mass < 0 {
			return fmt.Errorf("negative water stock")
		}
	}
	const rateScale = 1_000_000_000
	if water.PrecipRem < 0 || water.PrecipRem >= rateScale || water.SnowfallRem < 0 || water.SnowfallRem >= rateScale || water.EvapRem <= -rateScale || water.EvapRem >= rateScale {
		return fmt.Errorf("noncanonical forcing remainder")
	}
	return nil
}

func validateIce(ice model.V2IceState, water model.WaterState, area int64) error {
	if ice.LandIceSnowKg < 0 || ice.LandIceSnowKg > water.SnowKg || ice.LandSMB.MassKg < 0 || ice.ShelfSMB.MassKg < 0 || ice.Iceberg.MassKg < 0 {
		return fmt.Errorf("invalid cryosphere mass or land-snow partition")
	}
	masses := [...]int64{water.SnowKg - ice.LandIceSnowKg, ice.LandIceSnowKg, water.NonLandSnowKg, ice.LandSMB.MassKg, ice.ShelfSMB.MassKg, ice.Iceberg.MassKg}
	energies := [...]model.Energy{ice.BareSnowSensible, ice.LandIceSnowSensible, ice.NonLandSnowSensible, ice.LandSMB.Sensible, ice.ShelfSMB.Sensible, ice.Iceberg.Sensible}
	for index, energy := range energies {
		if energy.RemJ < 0 || energy.RemJ >= area || energy.Jm2 > 0 || (energy.Jm2 == 0 && energy.RemJ != 0) {
			return fmt.Errorf("noncanonical or above-melting solid sensible heat")
		}
		if masses[index] == 0 && energy != (model.Energy{}) {
			return fmt.Errorf("solid sensible heat has no corresponding mass")
		}
	}
	return nil
}

func routeRunoff(layout model.Grid, candidate []model.V2CellState, trace []model.V2CellTrace) error {
	for index, cell := range layout.Cells {
		mass := trace[index].Settled.Day.Flux.RunoffKg
		if mass == 0 {
			continue
		}
		target := cell.RunoffTo
		if mass < 0 || target < 0 || target >= len(candidate) || layout.Cells[target].OceanAreaM2() <= 0 {
			return fmt.Errorf("earth v2: cell %d has invalid runoff %d kg toward %d", index, mass, target)
		}
		if err := addMass(&candidate[target].Physical.Water.OceanLiquidKg, mass); err != nil {
			return cellError(target, "runoff receipt", err)
		}
		if err := addMass(&trace[target].RunoffInKg, mass); err != nil {
			return cellError(target, "runoff evidence", err)
		}
	}
	return nil
}

func routeSolids(layout model.Grid, candidate []model.V2CellState, trace []model.V2CellTrace, route func(model.Grid, []model.V2CellState, []model.V2CellTrace) error) error {
	if route != nil {
		if err := route(layout, candidate, trace); err != nil {
			return fmt.Errorf("earth v2: solid transfer: %w", err)
		}
		return nil
	}
	for index, cell := range trace {
		if cell.Settled.LandCalvingKg != 0 || cell.Settled.FixedNonLandCalvingKg != 0 {
			return fmt.Errorf("earth v2: cell %d emitted solid mass without a pinned solid-transfer operator", index)
		}
	}
	return nil
}

func addMass(target *int64, amount int64) error {
	if amount < 0 || *target < 0 || amount > math.MaxInt64-*target {
		return fmt.Errorf("whole-cell mass is negative or overflows int64")
	}
	*target += amount
	return nil
}

func addHeat(state, delta model.HeatState, area int64) (model.HeatState, error) {
	opening := [...]model.Energy{state.Air, state.Land, state.Ice, state.Sea}
	transfer := [...]model.Energy{delta.Air, delta.Land, delta.Ice, delta.Sea}
	var closing [4]model.Energy
	for index, energy := range opening {
		value, err := model.AddEnergy(energy, transfer[index], area)
		if err != nil {
			return model.HeatState{}, err
		}
		closing[index] = value
	}
	return model.HeatState{Air: closing[0], Land: closing[1], Ice: closing[2], Sea: closing[3]}, nil
}

func subtractHeat(state, delta model.HeatState, area int64) (model.HeatState, error) {
	values := [...]*model.Energy{&delta.Air, &delta.Land, &delta.Ice, &delta.Sea}
	for _, value := range values {
		if value.RemJ < 0 || value.RemJ >= area {
			return model.HeatState{}, fmt.Errorf("noncanonical heat transfer")
		}
		if value.RemJ == 0 {
			if value.Jm2 == math.MinInt64 {
				return model.HeatState{}, fmt.Errorf("heat transfer cannot be negated")
			}
			value.Jm2 = -value.Jm2
		} else {
			value.Jm2 = -1 - value.Jm2
			value.RemJ = area - value.RemJ
		}
	}
	return addHeat(state, delta, area)
}

func cellError(index int, process string, err error) error {
	return fmt.Errorf("earth v2: cell %d %s: %w", index, process, err)
}
