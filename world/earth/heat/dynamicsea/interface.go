package dynamicsea

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

// InterfaceResult pays only the actual phase conversion. UsedJ is a positive
// magnitude; BoundaryJ is the same signed receipt (negative when the column
// exports heat by freezing). UnusedJ is unspent energy, not a second heat
// credit. If a surface vanishes, re-solve the remaining exposure as open water
// or ungrounded ice rather than depositing the unused grant blindly.
type InterfaceResult struct {
	State                     Column
	PhaseKg                   int64
	UsedJ, UnusedJ, BoundaryJ model.WideJ
}

// MeltWithSurfaceHeat spends independently supplied surface heat on a solid
// parcel at its actual cold content. Water arrives at the declared interface
// temperature (fresh skin 0°C or the saline basal freezing point).
func MeltWithSurfaceHeat(c Column, grantJ model.WideJ, limitKg, interfaceMK int64) (InterfaceResult, error) {
	return payInterface(c, grantJ, limitKg, interfaceMK, false)
}

// FreezeWithSurfaceCooling uses an independently supplied outward heat grant.
// It removes a parcel at its actual liquid sensible enthalpy and adds solid at
// the freezing interface. Use Equilibrate, not this function, for an isolated
// supercooled open layer that should retain its own phase release.
func FreezeWithSurfaceCooling(c Column, outwardJ model.WideJ, limitKg, interfaceMK int64) (InterfaceResult, error) {
	return payInterface(c, outwardJ, limitKg, interfaceMK, true)
}

func payInterface(c Column, grantJ model.WideJ, limitKg, interfaceMK int64, freezing bool) (InterfaceResult, error) {
	if grantJ.High < 0 || limitKg < 0 || interfaceMK <= 0 || interfaceMK > ReferenceMK {
		return InterfaceResult{}, fmt.Errorf("dynamic sea: invalid heat grant, mass limit, or interface temperature")
	}
	if _, err := Diagnose(c); err != nil {
		return InterfaceResult{}, err
	}
	donorMass, recipientMass := c.IceKg, c.LiquidKg
	donorHeat := c.IceSensibleJ.BigInt()
	if freezing {
		donorMass, recipientMass = c.LiquidKg, c.IceKg
		donorHeat = c.LiquidSensibleJ.BigInt()
	}
	maximum := min(limitKg, donorMass, math.MaxInt64-recipientMass)
	if maximum == 0 || grantJ == (model.WideJ{}) {
		return InterfaceResult{State: c, UnusedJ: grantJ}, nil
	}
	grant := grantJ.BigInt()
	trial := func(mass int64) (removed, added, cost *big.Int, err error) {
		removed = new(big.Int).Mul(donorHeat, big.NewInt(mass))
		removed.Quo(removed, big.NewInt(donorMass))
		if freezing {
			added = iceSensibleBig(mass, interfaceMK)
			// Outward heat is the initial liquid parcel minus the newly
			// formed ice's sensible plus latent reference enthalpy.
			cost = new(big.Int).Sub(latentJ(mass), added)
			cost.Add(cost, removed)
		} else {
			liquid, err := freesurface.SensibleAtTemperature(mass, interfaceMK)
			if err != nil {
				return nil, nil, nil, err
			}
			added = liquid.BigInt()
			cost = new(big.Int).Add(latentJ(mass), added)
			cost.Sub(cost, removed)
		}
		if cost.Sign() <= 0 {
			return nil, nil, nil, fmt.Errorf("dynamic sea: supplied material temperatures do not support the requested phase heat direction")
		}
		return removed, added, cost, nil
	}
	mass, err := fundedMass(maximum, func(mass int64) (bool, error) {
		_, _, cost, err := trial(mass)
		return err == nil && cost.Cmp(grant) <= 0, err
	})
	if err != nil {
		return InterfaceResult{}, err
	}
	if mass == 0 {
		return InterfaceResult{State: c, UnusedJ: grantJ}, nil
	}
	removed, added, cost, err := trial(mass)
	if err != nil {
		return InterfaceResult{}, err
	}
	liquid, ice := c.LiquidSensibleJ.BigInt(), c.IceSensibleJ.BigInt()
	if freezing {
		c.LiquidKg, c.IceKg = c.LiquidKg-mass, c.IceKg+mass
		liquid.Sub(liquid, removed)
		ice.Add(ice, added)
	} else {
		c.LiquidKg, c.IceKg = c.LiquidKg+mass, c.IceKg-mass
		liquid.Add(liquid, added)
		ice.Sub(ice, removed)
	}
	result := InterfaceResult{State: c, PhaseKg: mass}
	for _, v := range []struct {
		from *big.Int
		to   *model.WideJ
	}{
		{liquid, &result.State.LiquidSensibleJ}, {ice, &result.State.IceSensibleJ},
		{cost, &result.UsedJ}, {new(big.Int).Sub(grant, cost), &result.UnusedJ},
	} {
		*v.to, err = model.WideJFromBig(v.from)
		if err != nil {
			return InterfaceResult{}, err
		}
	}
	result.BoundaryJ = result.UsedJ
	if freezing {
		result.BoundaryJ, err = model.NegateWideJ(result.UsedJ)
		if err != nil {
			return InterfaceResult{}, err
		}
	}
	if _, err := Diagnose(result.State); err != nil {
		return InterfaceResult{}, err
	}
	return result, nil
}
