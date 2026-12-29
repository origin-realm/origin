package cloudcaudit

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/v3audit/internal/retainedcloud"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

// Audit checks C against the actual preserved, already source-audited B
// result. It does not call CoreStep, PrepareV3, Adjust, SettleV3 or a producer
// ledger. B's raw physical audit and the native one-call/one-ACK boundary must
// remain in place; a typed trace cannot prove how often a callback was run.
func Audit(layout model.Grid, before cloudc.State, result cloudc.DayResult) error {
	n := len(layout.Cells)
	t := result.Trace
	after := result.State
	core := t.CoreResult
	if n == 0 || layout.Rows <= 0 || layout.Cols <= 0 || n/layout.Rows != layout.Cols || n%layout.Rows != 0 || before.Core.Day < 0 || before.Core.Day == math.MaxInt64 || len(before.Core.Dry) != n || len(before.Clouds) != n || len(after.Clouds) != n || len(after.Core.Dry) != n || len(t.Cells) != n || t.OpeningCut == "" || t.FalloutUnavailableReason == "" || t.Day != before.Core.Day+1 || after.Core.Day != t.Day || core.State.Day != t.Day || core.Trace.OpeningCut != t.OpeningCut || before.Identity != after.Identity || t.Identity != before.Identity {
		return fmt.Errorf("C independent audit: wrong original B cut/day/identity or incomplete C scope")
	}
	id := before.Identity
	for _, pin := range []string{id.BPhysicsSHA256, id.BAtmosphereSHA256, id.BPhysicalD0SHA256, id.ColumnsSHA256, id.CloudCodeSHA256, id.WindowRecipeSHA256, t.CoreStateSHA256} {
		if !retainedcloud.Digest(pin) {
			return fmt.Errorf("C independent audit: missing/noncanonical source pin")
		}
	}
	if id.CloudCodeSHA256 != "3dda721310b65eb6334b33fc125f04eae2cbedbfeb9c38d60787c65b0a0f7df9" || id.CloudRecipeID != cloud.ProfileID || id.FalloutPolicyID != "inactive-retain-cloud/v1" || id.WindowRecipeSHA256 != retainedcloud.WindowRecipe() {
		return fmt.Errorf("C independent audit: cloud/window/fallout law changed without its own identity")
	}
	if before.Core.Day == 0 && retainedcloud.LegacyCoreSHA(before.Core) != id.BPhysicalD0SHA256 {
		return fmt.Errorf("C independent audit: C did not retain the real exact B physical D0")
	}
	if retainedcloud.LegacyCoreSHA(core.State) != t.CoreStateSHA256 {
		return fmt.Errorf("C independent audit: original B state checksum is not the claimed actual B result")
	}
	if err := unchangedB(core.State, after.Core); err != nil {
		return err
	}
	columns := make([]cloudc.BColumn, n)
	for cell, c := range t.Cells {
		columns[cell] = c.Column
		if c.Cell != cell || layout.Cells[cell].AreaM2 <= 0 || !retainedcloud.PositiveFinite(c.Column.FixedPressurePa) || !retainedcloud.PositiveFinite(c.Column.DryMassKg) || !retainedcloud.PositiveFinite(c.Column.Geometry.SensibleCapacityJm2K) || c.Column.Geometry.AreaM2 != layout.Cells[cell].AreaM2 || c.Column.Geometry.SurfacePressurePa != c.Column.FixedPressurePa || c.Column.Geometry.SensibleCapacityJm2K != 1004*(c.Column.DryMassKg/float64(layout.Cells[cell].AreaM2)) {
			return fmt.Errorf("C independent audit cell %d: actual B pressure/dry mass/capacity changed", cell)
		}
		total := c.Column.FixedPressurePa / 9.80665 * float64(layout.Cells[cell].AreaM2)
		if c.Column.DryMassKg > math.Nextafter(math.Nextafter(total, math.Inf(1)), math.Inf(1)) {
			return fmt.Errorf("C independent audit: dry mass exceeds fixed B total pressure")
		}
	}
	if retainedcloud.ColumnsSHA(columns) != id.ColumnsSHA256 {
		return fmt.Errorf("C independent audit: actual fixed B column words differ from source pin")
	}
	var oldCloudW, newCloudW, oldCloudH, newCloudH, cond, dep, evap, subIce, deltaAir big.Int
	var oldLiquid, newLiquid, oldIce, newIce, oldVapor, postBVapor, newVapor big.Int
	unavailable := int64(0)
	for cell, c := range t.Cells {
		b := core.State.Dry[cell]
		actual := cloud.ColumnState{VaporKg: b.VaporKg, Sensible: b.Heat.Air, LiquidCloudKg: before.Clouds[cell].LiquidKg, IceCloudKg: before.Clouds[cell].IceKg}
		if c.Before != actual || before.Clouds[cell].LiquidKg < 0 || before.Clouds[cell].IceKg < 0 {
			return fmt.Errorf("C independent audit cell %d: cloud adjustment borrowed pre-B, future or another cell's pool", cell)
		}
		if err := retainedcloud.CheckCell(layout.Cells[cell].AreaM2, t.OpeningCut, t.CoreStateSHA256, id.WindowRecipeSHA256, c); err != nil {
			return fmt.Errorf("C independent audit cell %d: %w", cell, err)
		}
		if after.Core.Dry[cell].VaporKg != c.Final.State.VaporKg || after.Core.Dry[cell].Heat.Air != c.Final.State.Sensible || after.Clouds[cell] != (cloudc.Inventory{LiquidKg: c.Final.State.LiquidCloudKg, IceKg: c.Final.State.IceCloudKg}) {
			return fmt.Errorf("C independent audit: final actual cloud/air endpoints differ from persisted result")
		}
		oldCloudW.Add(&oldCloudW, add(i(before.Clouds[cell].LiquidKg), i(before.Clouds[cell].IceKg)))
		newCloudW.Add(&newCloudW, add(i(after.Clouds[cell].LiquidKg), i(after.Clouds[cell].IceKg)))
		oldLiquid.Add(&oldLiquid, i(before.Clouds[cell].LiquidKg))
		newLiquid.Add(&newLiquid, i(after.Clouds[cell].LiquidKg))
		oldIce.Add(&oldIce, i(before.Clouds[cell].IceKg))
		newIce.Add(&newIce, i(after.Clouds[cell].IceKg))
		oldVapor.Add(&oldVapor, i(before.Core.Dry[cell].VaporKg))
		postBVapor.Add(&postBVapor, i(b.VaporKg))
		newVapor.Add(&newVapor, i(after.Core.Dry[cell].VaporKg))
		oldCloudH.Sub(&oldCloudH, mul(before.Clouds[cell].IceKg, retainedcloud.FusionJ))
		newCloudH.Sub(&newCloudH, mul(after.Clouds[cell].IceKg, retainedcloud.FusionJ))
		p := c.Final.Phase
		cond.Add(&cond, i(p.CondensedLiquidKg))
		dep.Add(&dep, i(p.DepositedIceKg))
		evap.Add(&evap, i(p.ReEvaporatedLiquidKg))
		subIce.Add(&subIce, i(p.SublimatedIceKg))
		deltaAir.Add(&deltaAir, retainedcloud.WholeUnchecked(p.SensibleDelta, layout.Cells[cell].AreaM2))
		if !c.Final.CapacityAvailable {
			unavailable++
		}
	}
	oldW, oldH, oldC, err := coreInventory(layout, before.Core)
	if err != nil {
		return err
	}
	midW, midH, midC, err := coreInventory(layout, core.State)
	if err != nil {
		return err
	}
	newW, newH, newC, err := coreInventory(layout, after.Core)
	if err != nil {
		return err
	}
	if len(core.Trace.Prepared.Surface) != n {
		return fmt.Errorf("C independent audit: original B actual radiation trace missing")
	}
	sw, lw := new(big.Int), new(big.Int)
	for cell, s := range core.Trace.Prepared.Surface {
		for _, e := range []model.Energy{s.Dry.Bands.AirSW, s.Dry.Bands.SolidSW, s.Dry.Bands.WetSW} {
			j, err := retainedcloud.Whole(e, layout.Cells[cell].AreaM2)
			if err != nil || j.Sign() < 0 {
				return fmt.Errorf("C independent audit: invalid actual B absorbed radiation")
			}
			sw.Add(sw, j)
		}
		for _, e := range []model.Energy{s.Dry.Bands.AirLW, s.Dry.Bands.SolidLW, s.Dry.Bands.WetLW} {
			j, err := retainedcloud.Whole(e, layout.Cells[cell].AreaM2)
			if err != nil || j.Sign() < 0 {
				return fmt.Errorf("C independent audit: invalid actual B escaped radiation")
			}
			lw.Add(lw, j)
		}
	}
	// The established B ledger is canonical signed NET at its boundary.
	// Its two gross processes remain independently bound to every actual cell;
	// equal changes to both gross columns may never disappear into netting.
	heatIn, heatOut, err := checkGrossBoundary("heat", core.Budget.Process, "heat.absorbed_radiation_j", "heat.outgoing_radiation_j", sw, lw)
	if err != nil {
		return err
	}
	assimilation, respiration, err := checkCoreCarbon(before.Core, core.State, core.Trace.FinalDry.Flora)
	if err != nil {
		return err
	}
	carbonIn, carbonOut, err := checkGrossBoundary("carbon", core.Budget.Process, "flora.assimilation_kg_c", "flora.respiration_kg_c", assimilation, respiration)
	if err != nil {
		return err
	}
	if err := checkLedger("original B water", core.Budget.Water, oldW, midW, new(big.Int), new(big.Int)); err != nil {
		return err
	}
	if err := checkLedger("original B heat", core.Budget.Heat, oldH, midH, heatIn, heatOut); err != nil {
		return err
	}
	if err := checkLedger("original B carbon", core.Budget.Flora, oldC, midC, carbonIn, carbonOut); err != nil {
		return err
	}
	if err := checkLedger("C total water", result.Budget.Water, add(oldW, &oldCloudW), add(newW, &newCloudW), new(big.Int), new(big.Int)); err != nil {
		return err
	}
	if err := checkLedger("C total enthalpy", result.Budget.Heat, add(oldH, &oldCloudH), add(newH, &newCloudH), heatIn, heatOut); err != nil {
		return err
	}
	if err := checkLedger("C unchanged carbon", result.Budget.Flora, oldC, newC, carbonIn, carbonOut); err != nil {
		return err
	}
	for key, value := range core.Budget.Process {
		if strings.HasPrefix(key, "cloud_c.") {
			return fmt.Errorf("C independent audit: original B process map already used the separate C lane")
		}
		if result.Budget.Process[key] != value {
			return fmt.Errorf("C independent audit: original B paid request/process receipt changed")
		}
	}
	expected := map[string]string{"cloud_c.opening_liquid_kg": oldLiquid.String(), "cloud_c.closing_liquid_kg": newLiquid.String(), "cloud_c.opening_ice_kg": oldIce.String(), "cloud_c.closing_ice_kg": newIce.String(), "cloud_c.opening_vapor_kg": oldVapor.String(), "cloud_c.post_b_vapor_kg": postBVapor.String(), "cloud_c.closing_vapor_kg": newVapor.String(), "cloud_c.opening_vapor_plus_cloud_kg": add(&oldVapor, &oldCloudW).String(), "cloud_c.post_b_vapor_plus_cloud_kg": add(&postBVapor, &oldCloudW).String(), "cloud_c.closing_vapor_plus_cloud_kg": add(&newVapor, &newCloudW).String(), "cloud_c.condensed_liquid_kg": cond.String(), "cloud_c.deposited_ice_kg": dep.String(), "cloud_c.reevaporated_liquid_kg": evap.String(), "cloud_c.sublimated_ice_kg": subIce.String(), "cloud_c.actual_air_delta_j": deltaAir.String(), "cloud_c.fallout_liquid_kg": "0", "cloud_c.fallout_ice_kg": "0", "cloud_c.capacity_unavailable_cells": fmt.Sprint(unavailable)}
	if len(result.Budget.Process) != len(core.Budget.Process)+len(expected) {
		return fmt.Errorf("C independent audit: an ordinary source process was duplicated or an unreported lane added")
	}
	for k, v := range expected {
		if result.Budget.Process[k] != v {
			return fmt.Errorf("C independent audit: aggregate C process differs from independently checked cells")
		}
	}
	return nil
}

func unchangedB(base, next v3.State) error {
	if base.Day != next.Day || base.RunoffSHA256 != next.RunoffSHA256 || base.IceSupportsSHA256 != next.IceSupportsSHA256 || base.Wet.Scheme != next.Wet.Scheme || base.Wet.GraphSHA256 != next.Wet.GraphSHA256 || base.Wet.RouteSHA256 != next.Wet.RouteSHA256 || !slices.Equal(base.Wet.Nodes, next.Wet.Nodes) || !slices.Equal(base.Wet.PressureRemainderKg, next.Wet.PressureRemainderKg) || !slices.Equal(base.Runoff, next.Runoff) || !slices.Equal(base.Ice, next.Ice) || len(base.Dry) != len(next.Dry) {
		return fmt.Errorf("C independent audit: C changed an original B clock/ground/wet/runoff/ice field")
	}
	for i, b := range base.Dry {
		n := next.Dry[i]
		n.VaporKg = b.VaporKg
		n.Heat.Air = b.Heat.Air
		if n != b {
			return fmt.Errorf("C independent audit: C changed original B soil/plant/carry or non-air heat")
		}
	}
	return nil
}

// checkGrossBoundary preserves BOTH independently observed gross columns,
// then encodes their difference using B's existing one-sided net convention.
// It never adopts the main ledger's In/Out as evidence for either gross flow.
func checkGrossBoundary(name string, process map[string]string, inKey, outKey string, grossIn, grossOut *big.Int) (*big.Int, *big.Int, error) {
	if grossIn.Sign() < 0 || grossOut.Sign() < 0 {
		return nil, nil, fmt.Errorf("C independent audit: negative actual %s gross process", name)
	}
	for _, p := range []struct {
		key  string
		want *big.Int
	}{{inKey, grossIn}, {outKey, grossOut}} {
		got, err := decimal(process[p.key])
		if err != nil {
			return nil, nil, err
		}
		if err := eq("original B "+p.key, got, p.want); err != nil {
			return nil, nil, err
		}
	}
	net := sub(grossIn, grossOut)
	in, out := new(big.Int), new(big.Int)
	if net.Sign() >= 0 {
		in.Set(net)
	} else {
		out.Neg(net)
	}
	return in, out, nil
}

// Recompute gross carbon from each actual original-B plant receipt AND both
// persisted plant endpoints. A matching whole-world total cannot disguise a
// changed turnover, a swapped respiration source, or a same-bias gross pair.
func checkCoreCarbon(before, after v3.State, days []model.FloraDay) (*big.Int, *big.Int, error) {
	if len(before.Dry) != len(after.Dry) || len(days) != len(before.Dry) {
		return nil, nil, fmt.Errorf("C independent audit: original B per-cell plant receipts missing")
	}
	assimilation, respiration := new(big.Int), new(big.Int)
	for cell, d := range days {
		old, next := before.Dry[cell].Flora, after.Dry[cell].Flora
		f := d.Flux
		if d.State != next {
			return nil, nil, fmt.Errorf("C independent audit cell %d: actual B plant receipt/endpoints differ", cell)
		}
		for _, kg := range []int64{f.AssimilationKgC, f.TurnoverKgC, f.RespirationKgC, f.AutotrophicRespirationKgC, f.DetritusRespirationKgC} {
			if kg < 0 {
				return nil, nil, fmt.Errorf("C independent audit: negative actual original B carbon process")
			}
		}
		if err := eq(fmt.Sprintf("original B cell %d live carbon", cell), i(next.LiveKgC), add(i(old.LiveKgC), i(f.AssimilationKgC), i(-f.TurnoverKgC), i(-f.AutotrophicRespirationKgC))); err != nil {
			return nil, nil, err
		}
		if err := eq(fmt.Sprintf("original B cell %d detritus carbon", cell), i(next.DetritusKgC), add(i(old.DetritusKgC), i(f.TurnoverKgC), i(-f.DetritusRespirationKgC))); err != nil {
			return nil, nil, err
		}
		if err := eq(fmt.Sprintf("original B cell %d two respiration sources", cell), i(f.RespirationKgC), add(i(f.AutotrophicRespirationKgC), i(f.DetritusRespirationKgC))); err != nil {
			return nil, nil, err
		}
		assimilation.Add(assimilation, i(f.AssimilationKgC))
		respiration.Add(respiration, i(f.RespirationKgC))
	}
	return assimilation, respiration, nil
}
