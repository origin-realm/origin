package dynamicsea

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

// ForceLiquidAndFreeze pays a signed thermal flux to existing exposed water,
// with the phase change in the same exact transaction. It can handle a heat
// loss large enough that heating/cooling the liquid alone would yield an
// impossible intermediate temperature. It never melts the cover: a separate
// surface/basal phase payment owns that budget.
func ForceLiquidAndFreeze(c Column, grantJ model.WideJ, freezingMK, maxFreezeKg int64) (PhaseDay, error) {
	if c.LiquidKg <= 0 || maxFreezeKg < 0 || freezingMK <= 0 || freezingMK > ReferenceMK {
		return PhaseDay{}, fmt.Errorf("dynamic sea: forced liquid phase lacks wet stock or valid limits")
	}
	if _, err := Diagnose(c); err != nil {
		return PhaseDay{}, err
	}
	goal, err := freesurface.SensibleAtTemperature(c.LiquidKg, freezingMK)
	if err != nil {
		return PhaseDay{}, err
	}
	h := c.LiquidSensibleJ.BigInt()
	h.Add(h, grantJ.BigInt())
	if h.Cmp(goal.BigInt()) < 0 && maxFreezeKg > 0 {
		forced, err := equilibrateFreeze(c, h, freezingMK, min(maxFreezeKg, c.LiquidKg, math.MaxInt64-c.IceKg))
		if err != nil || forced.FrozenKg > 0 {
			return forced, err
		}
	}
	c.LiquidSensibleJ, err = model.WideJFromBig(h)
	if err != nil {
		return PhaseDay{}, err
	}
	_, err = Diagnose(c)
	return PhaseDay{State: c}, err
}
