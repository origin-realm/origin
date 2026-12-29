package v3audit

import (
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// terrainLiquid has exactly the two quantities which runoff.Liquid can own.
// It is not the four-phase wet-node pools type: every terrain node is still
// visited independently, including zero, unknown and retained inventories.
// The wide sensible value remains arbitrary-precision, signed, whole J.
type terrainLiquid struct {
	mass, sensible big.Int
}

func setTerrainWide(dst *big.Int, value model.WideJ) {
	// Independent signed two's-complement decode. Do not narrow the joules
	// to int64, normalize by cell area, or use the physical solver's codec.
	dst.SetInt64(value.High)
	dst.Lsh(dst, 64)
	var low big.Int
	low.SetUint64(value.Low)
	dst.Add(dst, &low)
}

func (p *terrainLiquid) setLiquid(value runoff.Liquid) {
	p.mass.SetInt64(value.Kg)
	setTerrainWide(&p.sensible, value.SensibleJ)
}

func (p *terrainLiquid) add(delta *terrainLiquid) {
	p.mass.Add(&p.mass, &delta.mass)
	p.sensible.Add(&p.sensible, &delta.sensible)
}

func (p *terrainLiquid) subtractParcel(parcel runoff.Liquid) {
	var kg, j big.Int
	kg.SetInt64(parcel.Kg)
	setTerrainWide(&j, parcel.SensibleJ)
	p.mass.Sub(&p.mass, &kg)
	p.sensible.Sub(&p.sensible, &j)
}

func (p *terrainLiquid) addParcel(parcel runoff.Liquid) {
	var kg, j big.Int
	kg.SetInt64(parcel.Kg)
	setTerrainWide(&j, parcel.SensibleJ)
	p.mass.Add(&p.mass, &kg)
	p.sensible.Add(&p.sensible, &j)
}

func (p *terrainLiquid) matches(actual runoff.Liquid) bool {
	if !p.mass.IsInt64() || p.mass.Int64() != actual.Kg {
		return false
	}
	var j big.Int
	setTerrainWide(&j, actual.SensibleJ)
	return p.sensible.Cmp(&j) == 0
}

// Construct the original four-slot error only after an exact mismatch. Its
// other six quantities are zero by the runoff.Liquid type, not ignored
// material. The wet-node four-phase checker is deliberately unchanged.
func (p *terrainLiquid) mismatch(name string, actual runoff.Liquid) error {
	got := liquidPools(actual)
	var want pools
	want.mass[liquidPool].Set(&p.mass)
	want.heat[liquidPool].Set(&p.sensible)
	return comparePools(name, &got, &want)
}
