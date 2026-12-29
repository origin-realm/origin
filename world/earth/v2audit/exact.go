package v2audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
)

func integer(value int64) *big.Int { return big.NewInt(value) }

func add(values ...*big.Int) *big.Int {
	total := new(big.Int)
	for _, value := range values {
		total.Add(total, value)
	}
	return total
}

func sub(left, right *big.Int) *big.Int  { return new(big.Int).Sub(left, right) }
func neg(value *big.Int) *big.Int        { return new(big.Int).Neg(value) }
func product(left, right int64) *big.Int { return new(big.Int).Mul(integer(left), integer(right)) }

// wide deliberately does not call the solver's codec or arithmetic helper.
func wide(value model.WideJ) *big.Int { return auditwhole.Decode(value) }

func energy(value model.Energy, area int64) *big.Int {
	return auditwhole.EnergyUnchecked(value, area)
}

func zeroes(count int) []*big.Int {
	values := make([]*big.Int, count)
	for index := range values {
		values[index] = new(big.Int)
	}
	return values
}

func transfer(values []*big.Int, from, to int, amount *big.Int) {
	values[from].Sub(values[from], amount)
	values[to].Add(values[to], amount)
}

func equal(name string, got, want *big.Int) error {
	if got.Cmp(want) != 0 {
		return fmt.Errorf("%s: got %s, want %s (residual %s)", name, got, want, sub(got, want))
	}
	return nil
}

func at(index int, err error) error { return fmt.Errorf("V2 audit: cell %d: %w", index, err) }

func (l *ledger) report() model.Ledger {
	residual := add(&l.closing, neg(&l.opening), neg(&l.in), &l.out)
	return model.Ledger{Opening: l.opening.String(), Closing: l.closing.String(), In: l.in.String(), Out: l.out.String(), Residual: residual.String()}
}

func integrate(rate int32, area, prior int64) (int64, int64, error) {
	return auditwhole.Daily(int64(rate), area, prior)
}

func waterStock(w model.WaterState) *big.Int {
	return add(integer(w.VaporKg), integer(w.SnowKg), integer(w.NonLandSnowKg), integer(w.LandLiquidKg), integer(w.OceanLiquidKg), integer(w.SeaIceKg))
}

func carbon(f model.FloraState) *big.Int { return add(integer(f.LiveKgC), integer(f.DetritusKgC)) }

func heatValues(heat model.HeatState) [4]model.Energy {
	return [4]model.Energy{heat.Air, heat.Land, heat.Ice, heat.Sea}
}

func enthalpy(state model.CellState, area int64) *big.Int {
	result := add(product(state.Water.VaporKg, model.VaporizationJPerKg), neg(product(state.Water.SnowKg, model.FusionJPerKg)), neg(product(state.Water.NonLandSnowKg, model.FusionJPerKg)), neg(product(state.Water.SeaIceKg, model.FusionJPerKg)))
	for _, heat := range heatValues(state.Heat) {
		result.Add(result, energy(heat, area))
	}
	return result
}

func demandValues(d model.WaterV2Demand) [4]int64 {
	return [4]int64{d.RainKg, d.SnowKg, d.DewKg, d.EvapKg}
}

func wetTarget(layout model.Grid, target int) bool {
	return target >= 0 && target < len(layout.Cells) && layout.Cells[target].OceanAreaM2() > 0
}

func openArea(cell model.Cell) int64 {
	if cell.JointKnown {
		return cell.OpenSeaM2
	}
	return cell.OceanAreaM2()
}

func checkCellGeometry(cell model.Cell) error {
	if cell.AreaM2 <= 0 || cell.LandPPM < 0 || cell.LandPPM > model.PartsPerMillion || cell.IcePPM < 0 || cell.IcePPM > model.PartsPerMillion {
		return fmt.Errorf("invalid area or raw mask")
	}
	if cell.JointKnown {
		areas := []int64{cell.LandIceM2, cell.LandNoIceM2, cell.NonLandIceM2, cell.OpenSeaM2}
		var sum big.Int
		for _, area := range areas {
			if area < 0 {
				return fmt.Errorf("negative joint surface area")
			}
			sum.Add(&sum, integer(area))
		}
		if sum.Cmp(integer(cell.AreaM2)) != 0 {
			return fmt.Errorf("joint areas do not partition the whole cell")
		}
	}
	return nil
}

func validWater(cell model.Cell, w model.WaterState) error {
	if w.VaporKg < 0 || w.SnowKg < 0 || w.NonLandSnowKg < 0 || w.LandLiquidKg < 0 || w.OceanLiquidKg < 0 || w.SeaIceKg < 0 ||
		w.PrecipRem < 0 || w.PrecipRem >= rateScale || w.SnowfallRem < 0 || w.SnowfallRem >= rateScale || w.EvapRem <= -rateScale || w.EvapRem >= rateScale {
		return fmt.Errorf("negative water stock or noncanonical forcing remainder")
	}
	if (cell.LandAreaM2() == 0 && (w.SnowKg != 0 || w.LandLiquidKg != 0)) || (cell.NonLandIceM2 == 0 && w.NonLandSnowKg != 0) ||
		(cell.OceanAreaM2() == 0 && w.OceanLiquidKg != 0) || (openArea(cell) == 0 && w.SeaIceKg != 0) {
		return fmt.Errorf("water is stored on a surface of zero applicable area")
	}
	return nil
}

func validFlux(f model.WaterFlux) error {
	for _, quantity := range []int64{f.PrecipKg, f.SnowfallKg, f.RunoffKg, f.MeltKg, f.SeaFreezeKg, f.SeaMeltKg, f.LandRainKg, f.SeaRainKg, f.LandSnowfallKg, f.SeaSnowfallKg, f.NonLandRainKg, f.NonLandSnowfallKg, f.NonLandMeltKg, f.NonLandDrainKg} {
		if quantity < 0 {
			return fmt.Errorf("negative phase, precipitation or runoff transfer")
		}
	}
	if f.SnowfallKg > f.PrecipKg {
		return fmt.Errorf("snow exceeds applied precipitation")
	}
	return nil
}
