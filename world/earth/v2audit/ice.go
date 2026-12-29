package v2audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

func iceMass(state model.V2IceState) *big.Int {
	return add(integer(state.LandSMB.MassKg), integer(state.ShelfSMB.MassKg), integer(state.Iceberg.MassKg))
}

func iceEnthalpy(state model.V2IceState, area int64) *big.Int {
	return add(energy(state.BareSnowSensible, area), energy(state.LandIceSnowSensible, area), energy(state.NonLandSnowSensible, area),
		energy(state.LandSMB.Sensible, area), energy(state.ShelfSMB.Sensible, area), energy(state.Iceberg.Sensible, area),
		neg(new(big.Int).Mul(iceMass(state), integer(model.FusionJPerKg))))
}

// checkIce checks explicit production transfers rather than reconstructing
// them from stock differences. LandIceSnowKg is part of physical SnowKg.
func checkIce(cell model.Cell, before, after model.V2CellState, step model.V2CellTrace) error {
	if err := validIce(cell, before); err != nil {
		return err
	}
	if err := validIce(cell, after); err != nil {
		return err
	}
	old, final, prepared := before.Ice, after.Ice, step.Emitted.Ice
	result, flux, area := step.Settled, step.Settled.IceFlux, cell.AreaM2
	if !step.Emitted.HasIce {
		return fmt.Errorf("V2 audit requires the explicit snow cold-content and solid-water law")
	}
	if step.WaterParams.DayOfYear < 1 || step.WaterParams.DayOfYear > 365 {
		return fmt.Errorf("ice law lacks its independently supplied calendar day")
	}
	if err := validIce(cell, model.V2CellState{Physical: model.CellState{Water: step.Emitted.Day.State}, Ice: prepared}); err != nil {
		return err
	}
	pf := step.Emitted.IceFlux
	if pf.LandSMBIn != (model.V2IceReservoir{}) || pf.ShelfSMBIn != (model.V2IceReservoir{}) || pf.IcebergMelt != (model.V2IceReservoir{}) || pf.IcebergWarming != (model.Energy{}) {
		return fmt.Errorf("pre-transport evaporation included a later ice process")
	}
	if err := snowEquation("prepared bare snow", before.Physical.Water.SnowKg-old.LandIceSnowKg, step.Emitted.Day.State.SnowKg-prepared.LandIceSnowKg, old.BareSnowSensible, prepared.BareSnowSensible, pf.Bare, model.V2IceReservoir{}, area); err != nil {
		return err
	}
	if err := snowEquation("prepared land-ice snow", old.LandIceSnowKg, prepared.LandIceSnowKg, old.LandIceSnowSensible, prepared.LandIceSnowSensible, pf.Land, model.V2IceReservoir{}, area); err != nil {
		return err
	}
	if err := snowEquation("prepared fixed-cover snow", before.Physical.Water.NonLandSnowKg, step.Emitted.Day.State.NonLandSnowKg, old.NonLandSnowSensible, prepared.NonLandSnowSensible, pf.Shelf, model.V2IceReservoir{}, area); err != nil {
		return err
	}
	if prepared.LandSMB != old.LandSMB || prepared.ShelfSMB != old.ShelfSMB || prepared.Iceberg != old.Iceberg || prepared.LandSMBRem != old.LandSMBRem || prepared.ShelfSMBRem != old.ShelfSMBRem {
		return fmt.Errorf("pre-transport evaporation modified an SMB or iceberg stock")
	}
	if prepared.LandOpeningSnowKg != old.LandOpeningSnowKg || prepared.ShelfOpeningSnowKg != old.ShelfOpeningSnowKg || step.Emitted.LandIceSnowKg != prepared.LandIceSnowKg {
		return fmt.Errorf("prepared annual opening or ice-snow identity changed")
	}
	if err := checkSnowFluxSplit(step); err != nil {
		return err
	}
	if err := snowEquation("bare snow", before.Physical.Water.SnowKg-old.LandIceSnowKg, after.Physical.Water.SnowKg-final.LandIceSnowKg, old.BareSnowSensible, final.BareSnowSensible, flux.Bare, model.V2IceReservoir{}, area); err != nil {
		return err
	}
	if err := snowEquation("land-ice snow", old.LandIceSnowKg, final.LandIceSnowKg, old.LandIceSnowSensible, final.LandIceSnowSensible, flux.Land, flux.LandSMBIn, area); err != nil {
		return err
	}
	if err := snowEquation("fixed-cover snow", before.Physical.Water.NonLandSnowKg, after.Physical.Water.NonLandSnowKg, old.NonLandSnowSensible, final.NonLandSnowSensible, flux.Shelf, flux.ShelfSMBIn, area); err != nil {
		return err
	}
	landBeforeAdmission := add(integer(old.LandIceSnowKg), integer(flux.Land.SnowfallKg), neg(integer(flux.Land.EvapKg)), neg(integer(flux.Land.MeltKg)))
	shelfBeforeAdmission := add(integer(before.Physical.Water.NonLandSnowKg), integer(flux.Shelf.SnowfallKg), neg(integer(flux.Shelf.EvapKg)), neg(integer(flux.Shelf.MeltKg)))
	if !landBeforeAdmission.IsInt64() || !shelfBeforeAdmission.IsInt64() {
		return fmt.Errorf("snow inventory exceeds its representation")
	}
	if err := annualSnow("land", step.WaterParams.DayOfYear, old.LandOpeningSnowKg, old.LandPersistentSnowKg, prepared.LandPersistentSnowKg,
		final.LandOpeningSnowKg, final.LandPersistentSnowKg, landBeforeAdmission.Int64(), flux.Land, pf.Land, flux.LandSMBIn, area,
		old.LandIceSnowSensible); err != nil {
		return err
	}
	if err := annualSnow("shelf", step.WaterParams.DayOfYear, old.ShelfOpeningSnowKg, old.ShelfPersistentSnowKg, prepared.ShelfPersistentSnowKg,
		final.ShelfOpeningSnowKg, final.ShelfPersistentSnowKg, shelfBeforeAdmission.Int64(), flux.Shelf, pf.Shelf, flux.ShelfSMBIn, area,
		old.NonLandSnowSensible); err != nil {
		return err
	}
	if err := smbEquation("land", old.LandSMB, final.LandSMB, old.LandSMBRem, final.LandSMBRem, step.WaterParams.LandCalvingConnected,
		result.LandCalvingKg, result.LandCalvingHeatJ, flux.LandSMBIn, flux.LandStrandedKg, area); err != nil {
		return err
	}
	if err := smbEquation("shelf", old.ShelfSMB, final.ShelfSMB, old.ShelfSMBRem, final.ShelfSMBRem, step.WaterParams.ShelfCalvingConnected,
		result.FixedNonLandCalvingKg, result.FixedNonLandCalvingHeatJ, flux.ShelfSMBIn, flux.ShelfStrandedKg, area); err != nil {
		return err
	}
	if err := icebergEquation(old.Iceberg, final.Iceberg, flux, step, area); err != nil {
		return err
	}
	local := final
	local.Iceberg.MassKg -= step.CalvingInKg
	local.Iceberg.Sensible = model.Energy{} // Compare its exact whole joules below, across area rebase.
	settled := result.Ice
	settled.Iceberg.Sensible = model.Energy{}
	if settled != local || energy(result.Ice.Iceberg.Sensible, area).Cmp(sub(energy(final.Iceberg.Sensible, area), wide(step.CalvingInHeatJ))) != 0 {
		return fmt.Errorf("settled cryosphere is not its exact local pre-receipt state")
	}
	return nil
}

func snowEquation(name string, beforeMass, afterMass int64, beforeCold, afterCold model.Energy, flux model.V2SnowFlux, admitted model.V2IceReservoir, area int64) error {
	if flux.SnowfallKg < 0 || flux.MeltKg < 0 || admitted.MassKg < 0 {
		return fmt.Errorf("%s has negative snowfall/melt/admission", name)
	}
	for _, e := range []model.Energy{flux.EvapCold, flux.MeltCold, flux.Conduction, admitted.Sensible} {
		if err := canonicalEnergy(e, area); err != nil {
			return err
		}
	}
	if energy(flux.MeltCold, area).Sign() > 0 || energy(admitted.Sensible, area).Sign() > 0 {
		return fmt.Errorf("%s exports positive cold energy", name)
	}
	if flux.EvapKg <= 0 && flux.EvapCold != (model.Energy{}) {
		return fmt.Errorf("%s deposits frost with undeclared incoming cold content", name)
	}
	if flux.EvapKg > 0 && energy(flux.EvapCold, area).Sign() > 0 {
		return fmt.Errorf("%s sublimates positive cold content", name)
	}
	if flux.MeltKg == 0 && flux.MeltCold != (model.Energy{}) {
		return fmt.Errorf("%s exports cold with zero melt", name)
	}
	if admitted.MassKg == 0 && admitted.Sensible != (model.Energy{}) {
		return fmt.Errorf("%s admits cold with no mass", name)
	}
	if err := equal(name+" mass", integer(afterMass), add(integer(beforeMass), integer(flux.SnowfallKg), neg(integer(flux.EvapKg)), neg(integer(flux.MeltKg)), neg(integer(admitted.MassKg)))); err != nil {
		return err
	}
	return equal(name+" cold", energy(afterCold, area), add(energy(beforeCold, area), neg(energy(flux.EvapCold, area)), neg(energy(flux.MeltCold, area)), energy(flux.Conduction, area), neg(energy(admitted.Sensible, area))))
}

func checkSnowFluxSplit(step model.V2CellTrace) error {
	for _, stage := range []struct {
		name string
		flow model.WaterDay
		ice  model.V2IceFlux
	}{{"prepared", step.Emitted.Day, step.Emitted.IceFlux}, {"settled", step.Settled.Day, step.Settled.IceFlux}} {
		f, i := stage.flow.Flux, stage.ice
		checks := []equation{
			{stage.name + " land liquid exchange split", integer(f.LandLiquidEvapKg), add(integer(i.Bare.LiquidEvapKg), integer(i.Land.LiquidEvapKg))},
			{stage.name + " shelf liquid exchange", integer(f.NonLandLiquidEvapKg), integer(i.Shelf.LiquidEvapKg)},
			{stage.name + " land snowfall split", integer(f.LandSnowfallKg), add(integer(i.Bare.SnowfallKg), integer(i.Land.SnowfallKg))},
			{stage.name + " shelf snowfall", integer(f.NonLandSnowfallKg), integer(i.Shelf.SnowfallKg)},
			{stage.name + " land snow exchange split", integer(f.SnowEvapKg), add(integer(i.Bare.EvapKg), integer(i.Land.EvapKg))},
			{stage.name + " shelf snow exchange", integer(f.NonLandSnowEvapKg), integer(i.Shelf.EvapKg)},
			{stage.name + " land snow melt split", integer(f.MeltKg), add(integer(i.Bare.MeltKg), integer(i.Land.MeltKg))},
			{stage.name + " shelf snow melt", integer(f.NonLandMeltKg), integer(i.Shelf.MeltKg)},
		}
		for _, c := range checks {
			if err := equal(c.name, c.got, c.want); err != nil {
				return err
			}
		}
	}
	return nil
}

func annualSnow(name string, day int, opening, persistent, preparedPersistent, nextOpening, nextPersistent, stock int64,
	flux, prepared model.V2SnowFlux, admitted model.V2IceReservoir, area int64, openingCold model.Energy) error {
	if preparedPersistent != max(0, persistent-max(0, prepared.EvapKg)) {
		return fmt.Errorf("%s prepared survivor identity changed", name)
	}
	survivingMass := add(integer(persistent), neg(integer(max(0, flux.EvapKg))), neg(integer(flux.MeltKg)))
	survivors := int64(0)
	if survivingMass.Sign() > 0 {
		survivors = survivingMass.Int64()
	}
	wantAdmission := int64(0)
	if day == 365 {
		wantAdmission = min(survivors, max(0, stock-opening))
	}
	if admitted.MassKg != wantAdmission {
		return fmt.Errorf("%s annual SMB admission is not positive accumulation with old survivors", name)
	}
	preCold := add(energy(openingCold, area), neg(energy(flux.EvapCold, area)), neg(energy(flux.MeltCold, area)), energy(flux.Conduction, area))
	if err := checkShare(name+" admitted snow cold", energy(admitted.Sensible, area), preCold, wantAdmission, stock); err != nil {
		return err
	}
	if day == 365 {
		opening, survivors = stock-wantAdmission, stock-wantAdmission
	}
	if nextOpening != opening || nextPersistent != survivors {
		return fmt.Errorf("%s annual opening/survivor state was reset or forged", name)
	}
	return nil
}

func smbEquation(name string, before, after model.V2IceReservoir, priorRem, nextRem int64, connected bool, out int64, cold model.WideJ, admission model.V2IceReservoir, stranded, area int64) error {
	const days int64 = 3650
	if priorRem < 0 || priorRem >= days || nextRem < 0 || nextRem >= days {
		return fmt.Errorf("%s SMB carry is not canonical", name)
	}
	wantOut, wantRem := int64(0), priorRem
	if before.MassKg == 0 {
		wantRem = 0
	} else if connected {
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(add(integer(before.MassKg), integer(priorRem)), integer(days), r)
		wantOut, wantRem = q.Int64(), r.Int64()
		if wantOut == before.MassKg {
			wantRem = 0
		}
	}
	if out != wantOut || nextRem != wantRem {
		return fmt.Errorf("%s daily SMB release or carry was changed", name)
	}
	if err := checkShare(name+" calved cold", wide(cold), energy(before.Sensible, area), out, before.MassKg); err != nil {
		return err
	}
	if err := equal(name+" SMB mass", integer(after.MassKg), add(integer(before.MassKg), neg(integer(out)), integer(admission.MassKg))); err != nil {
		return err
	}
	if err := equal(name+" SMB cold", energy(after.Sensible, area), add(energy(before.Sensible, area), neg(wide(cold)), energy(admission.Sensible, area))); err != nil {
		return err
	}
	wantStranded := int64(0)
	if !connected {
		wantStranded = after.MassKg
	}
	if stranded != wantStranded {
		return fmt.Errorf("%s stranded SMB inventory not reported", name)
	}
	return nil
}

func icebergEquation(before, after model.V2IceReservoir, flux model.V2IceFlux, step model.V2CellTrace, area int64) error {
	warming := energy(flux.IcebergWarming, area)
	if warming.Sign() < 0 {
		return fmt.Errorf("negative iceberg warming")
	}
	if flux.IcebergMelt.MassKg < 0 || flux.IcebergMelt.MassKg > before.MassKg {
		return fmt.Errorf("iceberg melt exceeds the opening local iceberg stock")
	}
	if err := checkShare("melted iceberg cold", energy(flux.IcebergMelt.Sensible, area), energy(before.Sensible, area), flux.IcebergMelt.MassKg, before.MassKg); err != nil {
		return err
	}
	remainingCold := add(energy(before.Sensible, area), neg(energy(flux.IcebergMelt.Sensible, area)), warming)
	if remainingCold.Sign() > 0 {
		return fmt.Errorf("iceberg warming passed the remaining stock's melting reference")
	}
	grant := step.WaterParams.IcebergMelt
	if err := canonicalEnergy(grant, area); err != nil {
		return err
	}
	if energy(grant, area).Sign() < 0 {
		return fmt.Errorf("negative iceberg heat grant")
	}
	spent := add(product(flux.IcebergMelt.MassKg, model.FusionJPerKg), neg(energy(flux.IcebergMelt.Sensible, area)), warming)
	otherSurfaceHeat := add(energy(step.Settled.Day.Latent.Sea, area), spent)
	available := add(energy(grant, area), otherSurfaceHeat)
	if spent.Sign() > 0 && spent.Cmp(available) > 0 {
		return fmt.Errorf("iceberg warming/melt exceeds its granted heat after other surface exchange")
	}
	if err := equal("iceberg mass", integer(after.MassKg), add(integer(before.MassKg), neg(integer(flux.IcebergMelt.MassKg)), integer(step.CalvingInKg))); err != nil {
		return err
	}
	return equal("iceberg cold", energy(after.Sensible, area), add(remainingCold, wide(step.CalvingInHeatJ)))
}

func checkShare(name string, got, joules *big.Int, take, mass int64) error {
	if take < 0 || mass < 0 || take > mass {
		return fmt.Errorf("%s: withdrawn parcel exceeds its source", name)
	}
	want := new(big.Int)
	if take != 0 {
		want.Quo(new(big.Int).Mul(joules, integer(take)), integer(mass))
	}
	return equal(name, got, want)
}

func validIce(cell model.Cell, state model.V2CellState) error {
	ice, water := state.Ice, state.Physical.Water
	if ice.LandIceSnowKg < 0 || ice.LandIceSnowKg > water.SnowKg || ice.LandSMBRem < 0 || ice.ShelfSMBRem < 0 {
		return fmt.Errorf("invalid land-ice snow split or solid-rate carry")
	}
	if ice.LandOpeningSnowKg < 0 || ice.ShelfOpeningSnowKg < 0 || ice.LandPersistentSnowKg < 0 || ice.LandPersistentSnowKg > min(ice.LandOpeningSnowKg, ice.LandIceSnowKg) ||
		ice.ShelfPersistentSnowKg < 0 || ice.ShelfPersistentSnowKg > min(ice.ShelfOpeningSnowKg, water.NonLandSnowKg) {
		return fmt.Errorf("invalid annual snow opening or surviving cohort")
	}
	if (cell.LandAreaM2() == cell.BareLandAreaM2() && (ice.LandIceSnowKg != 0 || ice.LandSMB.MassKg != 0)) ||
		(cell.BareLandAreaM2() == 0 && water.SnowKg != ice.LandIceSnowKg) ||
		(cell.NonLandIceM2 == 0 && ice.ShelfSMB.MassKg != 0) || (openArea(cell) == 0 && ice.Iceberg.MassKg != 0) {
		return fmt.Errorf("snow, SMB or iceberg occupies an absent support")
	}
	snow := []struct {
		name string
		mass int64
		cold model.Energy
	}{
		{"bare snow", water.SnowKg - ice.LandIceSnowKg, ice.BareSnowSensible},
		{"land-ice snow", ice.LandIceSnowKg, ice.LandIceSnowSensible},
		{"fixed-cover snow", water.NonLandSnowKg, ice.NonLandSnowSensible},
		{"land SMB", ice.LandSMB.MassKg, ice.LandSMB.Sensible},
		{"shelf SMB", ice.ShelfSMB.MassKg, ice.ShelfSMB.Sensible},
		{"iceberg", ice.Iceberg.MassKg, ice.Iceberg.Sensible},
	}
	for _, stock := range snow {
		if err := canonicalEnergy(stock.cold, cell.AreaM2); err != nil {
			return err
		}
		cold := energy(stock.cold, cell.AreaM2)
		if stock.mass < 0 || cold.Sign() > 0 || (stock.mass == 0 && cold.Sign() != 0) {
			return fmt.Errorf("%s has invalid mass/cold energy", stock.name)
		}
	}
	return nil
}
