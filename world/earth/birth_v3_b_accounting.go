package earth

import (
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
)

// A V3-B birth changes only the original atmospheric column. The caller
// supplies the same heat operator used at runtime, initialized at A's
// authored opening temperature without rounding through reported mK.
type v3BBirthAirEncoder func(cell model.Cell, column v3BBirthColumn, oldAir model.Energy) (model.Energy, error)

func applyV3BBirth(base v3.State, opening model.Budget, grid model.Grid, previous, current model.AirMesh, data []v3BBirthColumn, encode v3BBirthAirEncoder) (v3.State, model.Budget, error) {
	n := len(grid.Cells)
	if base.Day != 0 || n == 0 || len(base.Dry) != n || len(data) != n || len(previous.Cells) != n ||
		len(current.Cells) != n || encode == nil {
		return v3.State{}, model.Budget{}, fmt.Errorf("earth V3-B: a complete unadvanced A opening and matching B column sizes are required")
	}

	initialized := base
	initialized.Dry = slices.Clone(base.Dry)
	var prwChange, sensibleChange, potentialChange, parsed big.Int
	var dryMassChange big.Rat
	for i, cell := range grid.Cells {
		prior, column := previous.Cells[i], current.Cells[i]
		material := data[i]
		if prior.AreaM2 != cell.AreaM2 || column.AreaM2 != cell.AreaM2 ||
			math.Float64bits(prior.AltitudeM) != math.Float64bits(column.AltitudeM) ||
			math.Float64bits(column.MassKg) != math.Float64bits(material.DryMassKg()) ||
			prior.MassKg <= 0 || !validBirthFloat(prior.MassKg) || !validBirthFloat(prior.AltitudeM) {
			return v3.State{}, model.Budget{}, fmt.Errorf("earth V3-B: dry geometry, pressure or transport mass differs at cell %d", i)
		}
		old := base.Dry[i]
		newAir, err := encode(cell, material, old.Heat.Air)
		if err != nil {
			return v3.State{}, model.Budget{}, fmt.Errorf("earth V3-B: initial air at cell %d: %w", i, err)
		}
		newAirJ, err := model.WideJFromEnergy(newAir, cell.AreaM2)
		if err != nil {
			return v3.State{}, model.Budget{}, err
		}
		oldAirJ, err := model.WideJFromEnergy(old.Heat.Air, cell.AreaM2)
		if err != nil {
			return v3.State{}, model.Budget{}, err
		}
		prwChange.Add(&prwChange, parsed.SetInt64(material.VaporKg-old.VaporKg))
		sensibleChange.Add(&sensibleChange, newAirJ.BigInt()).Sub(&sensibleChange, oldAirJ.BigInt())
		oldPotential, err := model.RoundWideJ(prior.MassKg * (9.80665 * prior.AltitudeM))
		if err != nil {
			return v3.State{}, model.Budget{}, err
		}
		newPotential, err := model.RoundWideJ(column.MassKg * (9.80665 * column.AltitudeM))
		if err != nil {
			return v3.State{}, model.Budget{}, err
		}
		potentialChange.Add(&potentialChange, newPotential.BigInt()).Sub(&potentialChange, oldPotential.BigInt())

		oldMass := new(big.Rat).SetFloat64(prior.MassKg)
		newMass := new(big.Rat).SetInt64(material.DryMassWholeKg)
		newMass.Add(newMass, new(big.Rat).SetFrac64(int64(material.DryMassRemainder), v3BDryMassDenominator))
		dryMassChange.Add(&dryMassChange, newMass.Sub(newMass, oldMass))
		initialized.Dry[i].Heat.Air = newAir
		initialized.Dry[i].VaporKg = material.VaporKg
	}

	latentChange := new(big.Int).Mul(&prwChange, big.NewInt(model.VaporizationJPerKg))
	heatChange := new(big.Int).Add(&sensibleChange, latentChange)
	water, err := replaceV3BBirthLedger(opening.Water, &prwChange)
	if err != nil {
		return v3.State{}, model.Budget{}, err
	}
	heat, err := replaceV3BBirthLedger(opening.Heat, heatChange)
	if err != nil {
		return v3.State{}, model.Budget{}, err
	}
	return initialized, model.Budget{Water: water, Heat: heat, Flora: opening.Flora, Process: map[string]string{
		"opening.b_minus_a_column_vapor_kg":                prwChange.String(),
		"opening.b_minus_a_dry_column_mass_kg_numerator":   dryMassChange.Num().String(),
		"opening.b_minus_a_dry_column_mass_kg_denominator": dryMassChange.Denom().String(),
		"opening.b_minus_a_air_sensible_j":                 sensibleChange.String(),
		"opening.b_minus_a_vapor_latent_j":                 latentChange.String(),
		"opening.b_minus_a_static_dry_geopotential_j":      potentialChange.String(),
	}}, nil
}

func validBirthFloat(x float64) bool { return !math.IsInf(x, 0) && !math.IsNaN(x) }

// A different prescribed initial condition is not a day of exchange. Its
// differences are displayed separately from real fluxes across a day boundary.
func replaceV3BBirthLedger(prior model.Ledger, delta *big.Int) (model.Ledger, error) {
	value, ok := new(big.Int).SetString(prior.Opening, 10)
	if !ok || prior.Opening != prior.Closing || prior.In != "0" || prior.Out != "0" || prior.Residual != "0" {
		return model.Ledger{}, fmt.Errorf("earth V3-B: previous budget is not a closed D0 inventory")
	}
	after := value.Add(value, delta).String()
	return model.Ledger{Opening: after, Closing: after, In: "0", Out: "0", Residual: "0"}, nil
}
