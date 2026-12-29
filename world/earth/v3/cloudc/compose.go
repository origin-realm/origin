package cloudc

import (
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

type Operators struct {
	OpeningCut string
	Identity   Identity
	Columns    []BColumn
	// The actual unchanged B day, with its original paid source audit.
	CoreStep     func(model.Grid, v3.State, []model.Forcing, []model.V2Drivers) (v3.DayResult, error)
	CoreStateSHA func(v3.State) (string, error)
	// Must explicitly report unavailable when a credible remaining window
	// has not been established. No nil/default or borrowed E/P grant exists.
	RemainingWindows func(cut, coreSHA string, postB v3.State) ([]WindowWitness, error)
}

type CellTrace struct {
	Cell                  int
	Column                BColumn
	Before                cloud.ColumnState
	BeforeAirK, AfterAirK float64
	WindowWitness         WindowWitness
	Window                cloud.ThermalWindow
	Adjustment            cloud.DiagnosticResult
	RemainingWindow       cloud.ThermalWindow
	Offer                 cloud.FalloutOfferV3
	Fallout               cloud.FalloutReceiptV3
	Final                 cloud.DiagnosticResult
}

type Trace struct {
	OpeningCut string
	Day        int64
	Identity   Identity
	// Original B result is preserved, not rewritten with C's Air/V.
	CoreResult               v3.DayResult
	CoreStateSHA256          string
	FalloutUnavailableReason string
	Cells                    []CellTrace
}

type DayResult struct {
	State  State
	Budget model.Budget // exact candidate ledger, not independent acceptance
	Trace  Trace
}

// ComputeDetailed calls B exactly once, then appends the local C adjustment.
// Plant/ground/sea/ice/runoff processes remain B's original settled results.
// The native host still owes an independent C audit and one world ACK; this
// function neither publishes, routes fallout nor replaces a B receipt.
func ComputeDetailed(layout model.Grid, before State, forcing []model.Forcing, drivers []model.V2Drivers, ops Operators) (DayResult, error) {
	n := len(layout.Cells)
	if n == 0 || len(before.Core.Dry) != n || len(before.Clouds) != n || len(forcing) != n || len(drivers) != n || len(ops.Columns) != n || before.Core.Day < 0 || before.Core.Day == math.MaxInt64 ||
		ops.OpeningCut == "" || ops.CoreStep == nil || ops.CoreStateSHA == nil || ops.RemainingWindows == nil || before.Identity != ops.Identity {
		return DayResult{}, fmt.Errorf("C compose: incomplete exact B opening, separate clouds or real operator binding")
	}
	if err := validateIdentity(ops.Identity, ops.Columns); err != nil {
		return DayResult{}, err
	}
	for i, c := range ops.Columns {
		g, err := cloud.V3BGeometry(layout.Cells[i].AreaM2, c.FixedPressurePa, c.DryMassKg)
		if err != nil || g != c.Geometry || before.Clouds[i].LiquidKg < 0 || before.Clouds[i].IceKg < 0 || drivers[i].DayOfYear != int(before.Core.Day%365)+1 {
			return DayResult{}, fmt.Errorf("C compose cell %d: changed B geometry, cloud stock or day", i)
		}
	}
	// No new P/E integration, no alternate call and no ordinary source retry.
	core, err := ops.CoreStep(layout, cloneCore(before.Core), slices.Clone(forcing), slices.Clone(drivers))
	if err != nil {
		return DayResult{}, fmt.Errorf("C compose unchanged B day: %w", err)
	}
	if core.Trace.OpeningCut != ops.OpeningCut || core.State.Day != before.Core.Day+1 || len(core.State.Dry) != n || core.State.RunoffSHA256 != before.Core.RunoffSHA256 || core.State.IceSupportsSHA256 != before.Core.IceSupportsSHA256 ||
		core.Budget.Water.Residual != "0" || core.Budget.Heat.Residual != "0" || core.Budget.Flora.Residual != "0" {
		return DayResult{}, fmt.Errorf("C compose: B did not return one complete, source-settled common day")
	}
	sha, err := ops.CoreStateSHA(cloneCore(core.State))
	if err != nil || sha == "" {
		return DayResult{}, fmt.Errorf("C compose: original B candidate state reference unavailable: %v", err)
	}
	windows, err := ops.RemainingWindows(ops.OpeningCut, sha, cloneCore(core.State))
	if err != nil {
		return DayResult{}, err
	}
	if len(windows) != n {
		return DayResult{}, fmt.Errorf("C compose: real remaining air-window witness missing")
	}
	next := State{Identity: before.Identity, Core: cloneCore(core.State), Clouds: make([]Inventory, n)}
	trace := Trace{OpeningCut: ops.OpeningCut, Day: core.State.Day, Identity: before.Identity, CoreResult: core, CoreStateSHA256: sha, FalloutUnavailableReason: "inactive C fallout: no scheduled actual receiving/thermal acceptance contract", Cells: make([]CellTrace, n)}
	for i, c := range ops.Columns {
		actual := cloud.ColumnState{VaporKg: core.State.Dry[i].VaporKg, Sensible: core.State.Dry[i].Heat.Air,
			LiquidCloudKg: before.Clouds[i].LiquidKg, IceCloudKg: before.Clouds[i].IceKg}
		window, err := actualWindow(c.Geometry.AreaM2, ops.OpeningCut, sha, i, actual.Sensible, windows[i], ops.Identity.WindowRecipeSHA256)
		if err != nil {
			return DayResult{}, err
		}
		prepared, err := cloud.PrepareV3(ops.OpeningCut, c.Geometry, actual, window)
		if err != nil {
			return DayResult{}, fmt.Errorf("C compose cell %d real cloud adjustment: %w", i, err)
		}
		offer := prepared.Offer()
		// Explicit inactive fallout identity: zero final acceptance, not all
		// offered inventory, even on the last day of a requested run.
		receipt := cloud.FalloutReceiptV3{OpeningCut: offer.OpeningCut, OfferID: offer.ID}
		final, err := cloud.SettleV3(prepared, receipt)
		if err != nil {
			return DayResult{}, err
		}
		if err := verifyCell(c.Geometry.AreaM2, actual, final); err != nil {
			return DayResult{}, err
		}
		beforeK, err := cloud.AirTemperatureK(c.Geometry, actual.Sensible)
		if err != nil {
			return DayResult{}, err
		}
		afterK, err := cloud.AirTemperatureK(c.Geometry, final.State.Sensible)
		if err != nil {
			return DayResult{}, err
		}
		next.Core.Dry[i].Heat.Air, next.Core.Dry[i].VaporKg = final.State.Sensible, final.State.VaporKg
		next.Clouds[i] = Inventory{LiquidKg: final.State.LiquidCloudKg, IceKg: final.State.IceCloudKg}
		trace.Cells[i] = CellTrace{Cell: i, Column: c, Before: actual, BeforeAirK: beforeK, AfterAirK: afterK, WindowWitness: windows[i], Window: window,
			Adjustment: prepared.Adjustment(), RemainingWindow: prepared.RemainingWindow(), Offer: offer, Fallout: receipt, Final: final}
	}
	budget, err := composedBudget(before, core.Budget, trace.Cells)
	if err != nil {
		return DayResult{}, err
	}
	return DayResult{State: next, Budget: budget, Trace: trace}, nil
}
