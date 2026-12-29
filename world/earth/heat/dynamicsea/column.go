// Package dynamicsea supplies thermal operators for the independently
// versioned dynamic liquid layer. It does not reinterpret V1/V2 sea stores.
package dynamicsea

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

const (
	ReferenceMK      = freesurface.SensibleReferenceMK
	ReferenceFusionJ = model.FusionJPerKg // between liquid and ice at ReferenceMK.
	IceCpJPerKgK     = 2050               // effective ice sensible capacity.
)

// Column uses kg freshwater equivalent, and sensible heat relative to 0°C
// within each phase. Actual ice enthalpy also includes -ReferenceFusionJ/kg.
// A frozen/dry liquid store has zero sensible heat, not an implied temperature.
type Column struct {
	LiquidKg, IceKg               int64
	LiquidSensibleJ, IceSensibleJ model.WideJ
}

type Diagnostics struct {
	LiquidMK, IceMK                       int32
	LiquidK, IceK                         float64
	LiquidCapacityJPerK, IceCapacityJPerK float64
	HasLiquid, HasIce                     bool
}

// Diagnose keeps liquid mixed-layer and bulk ice temperatures distinct. The
// bulk solid temperature is not the skin temperature under a thermal barrier.
func Diagnose(c Column) (Diagnostics, error) {
	if c.LiquidKg < 0 || c.IceKg < 0 || c.IceSensibleJ.High >= 0 && c.IceSensibleJ != (model.WideJ{}) ||
		c.IceKg == 0 && c.IceSensibleJ != (model.WideJ{}) {
		return Diagnostics{}, fmt.Errorf("dynamic sea: invalid liquid/ice stock or ice sensible heat")
	}
	liquid, err := freesurface.SeaTemperatureMK(c.LiquidKg, c.LiquidSensibleJ)
	if err != nil {
		return Diagnostics{}, err
	}
	out := Diagnostics{LiquidMK: liquid, HasLiquid: c.LiquidKg > 0, HasIce: c.IceKg > 0}
	if out.HasLiquid {
		out.LiquidCapacityJPerK = float64(c.LiquidKg) * freesurface.SensibleCpJPerKgK
		out.LiquidK = float64(ReferenceMK)/1000 + joules(c.LiquidSensibleJ)/out.LiquidCapacityJPerK
		if out.LiquidK <= 0 || math.IsInf(out.LiquidK, 0) {
			return Diagnostics{}, fmt.Errorf("dynamic sea: nonpositive or nonfinite liquid temperature")
		}
	}
	if out.HasIce {
		out.IceCapacityJPerK = float64(c.IceKg) * IceCpJPerKgK
		out.IceK = float64(ReferenceMK)/1000 + joules(c.IceSensibleJ)/out.IceCapacityJPerK
		if out.IceK <= 0 {
			return Diagnostics{}, fmt.Errorf("dynamic sea: nonpositive ice temperature")
		}
		out.IceMK = int32(math.Round(1000 * out.IceK))
	}
	return out, nil
}

// IceSensibleAtMK is parallel to freesurface.SensibleAtTemperature, with
// solid heat capacity. As with that API, fractional joules truncate toward 0.
func IceSensibleAtMK(massKg, temperatureMK int64) (model.WideJ, error) {
	if massKg < 0 || temperatureMK <= 0 || temperatureMK > ReferenceMK {
		return model.WideJ{}, fmt.Errorf("dynamic sea: invalid solid stock or temperature")
	}
	return model.WideJFromBig(iceSensibleBig(massKg, temperatureMK))
}

func iceSensibleBig(massKg, temperatureMK int64) *big.Int {
	value := new(big.Int).Mul(big.NewInt(massKg), big.NewInt(IceCpJPerKgK))
	value.Mul(value, big.NewInt(temperatureMK-ReferenceMK))
	return value.Quo(value, big.NewInt(1000))
}

func joules(v model.WideJ) float64 {
	value, _ := new(big.Float).SetInt(v.BigInt()).Float64()
	return value
}
