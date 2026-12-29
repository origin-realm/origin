package dynamicsea

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

// PhaseReference separates the two phase sensible enthalpies from the
// reference latent term. Using Lf alone at seawater Tf would overpay by
// 3671.55 J/kg before whole-stock quantization at Tf=271.35 K.
type PhaseReference struct {
	LiquidSensibleJ, IceSensibleJ, FusionDifferenceJ model.WideJ
}

func PhaseAtMK(massKg, freezingMK int64) (PhaseReference, error) {
	if freezingMK <= 0 || freezingMK > ReferenceMK {
		return PhaseReference{}, fmt.Errorf("dynamic sea: invalid interface freezing temperature")
	}
	liquid, err := freesurface.SensibleAtTemperature(massKg, freezingMK)
	if err != nil {
		return PhaseReference{}, err
	}
	ice, err := IceSensibleAtMK(massKg, freezingMK)
	if err != nil {
		return PhaseReference{}, err
	}
	value := new(big.Int).Sub(liquid.BigInt(), ice.BigInt())
	value.Add(value, latentJ(massKg))
	difference, err := model.WideJFromBig(value)
	return PhaseReference{liquid, ice, difference}, err
}

// PhaseLimits are available opening-stock amounts. A caller can restrict the
// open/covered face share but must not use them as an ice-thickness cap.
type PhaseLimits struct {
	FreezeKg, MeltKg int64
}

type PhaseDay struct {
	State                      Column
	FrozenKg, MeltedKg         int64
	IceSensibleCarriedJ        model.WideJ // Signed energy of the actual solid parcel.
	ThermalPhaseJ              model.WideJ // Positive heat released in freezing; negative in melting.
	UnmixedColdToExhaustedIceJ model.WideJ // Residual transferred when the last liquid freezes.
}

// Equilibrate spends only the incoming stock and its heat relative to the
// interface temperature. It moves the greatest whole mass that does not
// overstep the temperature threshold, with any sub-kilogram energy left in
// the material. There is no new external energy or boundary mass.
func Equilibrate(c Column, freezingMK int64, limits PhaseLimits) (PhaseDay, error) {
	if limits.FreezeKg < 0 || limits.MeltKg < 0 || freezingMK <= 0 || freezingMK > ReferenceMK {
		return PhaseDay{}, fmt.Errorf("dynamic sea: invalid phase limits or freezing temperature")
	}
	if _, err := Diagnose(c); err != nil {
		return PhaseDay{}, err
	}
	if c.LiquidKg == 0 {
		return PhaseDay{State: c}, nil // A covered/dry column has no liquid sensible source for melting.
	}
	goal, err := freesurface.SensibleAtTemperature(c.LiquidKg, freezingMK)
	if err != nil {
		return PhaseDay{}, err
	}
	h := c.LiquidSensibleJ.BigInt()
	switch h.Cmp(goal.BigInt()) {
	case -1:
		return equilibrateFreeze(c, h, freezingMK, min(limits.FreezeKg, c.LiquidKg, math.MaxInt64-c.IceKg))
	case 1:
		return equilibrateMelt(c, h, freezingMK, min(limits.MeltKg, c.IceKg, math.MaxInt64-c.LiquidKg))
	default:
		return PhaseDay{State: c}, nil
	}
}

func equilibrateFreeze(c Column, liquid *big.Int, freezingMK, maximum int64) (PhaseDay, error) {
	trial := func(kg int64) (*big.Int, *big.Int) {
		solid := iceSensibleBig(kg, freezingMK)
		// Move the new solid parcel's entire enthalpy out of liquid. Moving
		// only its sensible part would omit the water-to-ice phase release.
		liquidLeft := new(big.Int).Add(liquid, latentJ(kg))
		liquidLeft.Sub(liquidLeft, solid)
		return liquidLeft, solid
	}
	kg, err := fundedMass(maximum, func(kg int64) (bool, error) {
		left, _ := trial(kg)
		goal, err := freesurface.SensibleAtTemperature(c.LiquidKg-kg, freezingMK)
		return err == nil && left.Cmp(goal.BigInt()) <= 0, err
	})
	if err != nil || kg == 0 {
		return PhaseDay{State: c}, err
	}
	left, solid := trial(kg)
	expectedSolid := new(big.Int).Set(solid)
	residue := new(big.Int)
	if kg == c.LiquidKg {
		// The last liquid cannot retain negative sensible heat when absent.
		// Any remaining physical cold goes with that newly frozen mass.
		residue.Set(left)
		solid.Add(solid, left)
		left.SetInt64(0)
	}
	ref, err := freesurface.SensibleAtTemperature(kg, freezingMK)
	if err != nil {
		return PhaseDay{}, err
	}
	released := new(big.Int).Add(ref.BigInt(), latentJ(kg))
	released.Sub(released, expectedSolid)
	return phaseResult(c, left, new(big.Int).Add(c.IceSensibleJ.BigInt(), solid), solid, released, residue, kg, 0)
}

func equilibrateMelt(c Column, liquid *big.Int, freezingMK, maximum int64) (PhaseDay, error) {
	solidTotal := c.IceSensibleJ.BigInt()
	trial := func(kg int64) (*big.Int, *big.Int) {
		solid := new(big.Int).Mul(solidTotal, big.NewInt(kg))
		solid.Quo(solid, big.NewInt(c.IceKg))
		liquidAfter := new(big.Int).Sub(liquid, latentJ(kg))
		return liquidAfter.Add(liquidAfter, solid), solid
	}
	kg, err := fundedMass(maximum, func(kg int64) (bool, error) {
		left, _ := trial(kg)
		goal, err := freesurface.SensibleAtTemperature(c.LiquidKg+kg, freezingMK)
		return err == nil && left.Cmp(goal.BigInt()) >= 0, err
	})
	if err != nil || kg == 0 {
		return PhaseDay{State: c}, err
	}
	left, solid := trial(kg)
	ref, err := freesurface.SensibleAtTemperature(kg, freezingMK)
	if err != nil {
		return PhaseDay{}, err
	}
	consumed := new(big.Int).Sub(solid, latentJ(kg))
	consumed.Sub(consumed, ref.BigInt())
	return phaseResult(c, left, new(big.Int).Sub(solidTotal, solid), solid, consumed, new(big.Int), 0, kg)
}

func latentJ(mass int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(mass), big.NewInt(ReferenceFusionJ))
}

func phaseResult(c Column, liquid, ice, carried, phaseHeat, residue *big.Int, frozen, melted int64) (PhaseDay, error) {
	result := PhaseDay{
		State:    Column{LiquidKg: c.LiquidKg - frozen + melted, IceKg: c.IceKg + frozen - melted},
		FrozenKg: frozen, MeltedKg: melted,
	}
	for _, v := range []struct {
		from *big.Int
		to   *model.WideJ
	}{
		{liquid, &result.State.LiquidSensibleJ}, {ice, &result.State.IceSensibleJ},
		{carried, &result.IceSensibleCarriedJ}, {phaseHeat, &result.ThermalPhaseJ}, {residue, &result.UnmixedColdToExhaustedIceJ},
	} {
		converted, err := model.WideJFromBig(v.from)
		if err != nil {
			return PhaseDay{}, err
		}
		*v.to = converted
	}
	if _, err := Diagnose(result.State); err != nil {
		return PhaseDay{}, err
	}
	return result, nil
}

// Find the last affordable integer mass without overflowing a midpoint or
// converting a large int64 stock to the platform's int size.
func fundedMass(maximum int64, affordable func(int64) (bool, error)) (int64, error) {
	low, high := int64(0), maximum
	for low < high {
		middle := low + (high-low)/2 + 1
		ok, err := affordable(middle)
		if err != nil {
			return 0, err
		}
		if ok {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return low, nil
}
