package heat

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

// FixedIceThermalSupportV3 identifies exactly one grounded-ice or fixed-shelf
// surface support, not its runoff/iceberg receiver or covered seawater.
type FixedIceThermalSupportV3 struct {
	ID, Cell int
	AreaM2   int64
	Shelf    bool
}

// FixedIceHeatV3 is a one-day allocation of the preserved common Ice active
// layer. At the opening split each joule has only one surface payer. Later
// transactions operate on this allocation's residual, never on a fresh share
// of the whole bank or a marine temperature.
type FixedIceHeatV3 struct {
	Support FixedIceThermalSupportV3
	state   model.WideJ
}

func SplitFixedIceHeatV3(cell model.Cell, ice model.Energy, supports []FixedIceThermalSupportV3) ([]FixedIceHeatV3, error) {
	if !cell.JointKnown || cell.AreaM2 <= 0 || cell.IceSurfaceAreaM2() > cell.AreaM2 {
		return nil, fmt.Errorf("heat V3-A: fixed heat allocations require exact four-facet geometry")
	}
	total, err := model.WideJFromEnergy(ice, cell.AreaM2)
	if err != nil || total.High < 0 || (len(supports) == 0) != (cell.IceSurfaceAreaM2() == 0) ||
		(total == (model.WideJ{})) != (cell.IceSurfaceAreaM2() == 0) {
		return nil, fmt.Errorf("heat V3-A: fixed heat does not match the opening support")
	}
	result := make([]FixedIceHeatV3, len(supports))
	var land, shelf int64
	last := -1
	for i, s := range supports {
		if s.ID <= last || s.AreaM2 <= 0 || s.AreaM2 > cell.IceSurfaceAreaM2()-land-shelf || s.Cell != cell.Row*(2*cell.GridRows)+cell.Col {
			return nil, fmt.Errorf("heat V3-A: invalid ordered fixed heat support %d", s.ID)
		}
		last = s.ID
		before := land + shelf
		if s.Shelf {
			shelf += s.AreaM2
		} else {
			land += s.AreaM2
		}
		whole := total.BigInt()
		after := new(big.Int).Mul(whole, big.NewInt(land+shelf))
		after.Quo(after, big.NewInt(cell.IceSurfaceAreaM2()))
		beforeJ := new(big.Int).Mul(whole, big.NewInt(before))
		beforeJ.Quo(beforeJ, big.NewInt(cell.IceSurfaceAreaM2()))
		allocated, err := model.WideJFromBig(after.Sub(after, beforeJ))
		if err != nil || allocated == (model.WideJ{}) {
			return nil, fmt.Errorf("heat V3-A: no sensible heat for fixed support %d", s.ID)
		}
		result[i] = FixedIceHeatV3{Support: s, state: allocated}
	}
	if land != cell.LandIceM2 || shelf != cell.NonLandIceM2 {
		return nil, fmt.Errorf("heat V3-A: fixed heat support areas do not match classes")
	}
	return result, nil
}

func (h FixedIceHeatV3) SensibleJ() model.WideJ { return h.state }

func (h FixedIceHeatV3) TemperatureMK() int32 {
	return int32(floatJoulesV3(h.state)*1000/float64(iceCapacity)/float64(h.Support.AreaM2) + 0.5)
}

func (h FixedIceHeatV3) CoolingJ() model.WideJ { return h.above(minimumCoolingMK) }
func (h FixedIceHeatV3) MeltJ() model.WideJ    { return h.above(freshwaterFreezingMK) }

func (h FixedIceHeatV3) above(temperatureMK int64) model.WideJ {
	if h.Support.AreaM2 == 0 {
		return model.WideJ{}
	}
	threshold := amountAtMK(h.Support.AreaM2, iceCapacity, temperatureMK, h.Support.AreaM2)
	ref, _ := model.WideJFromEnergy(threshold, h.Support.AreaM2)
	remaining := new(big.Int).Sub(h.state.BigInt(), ref.BigInt())
	if remaining.Sign() <= 0 {
		return model.WideJ{}
	}
	result, _ := model.WideJFromBig(remaining) // Difference of two nonnegative, bounded values.
	return result
}

// PaySublimation accepts the water operator's actual, not requested, cost.
func (h FixedIceHeatV3) PaySublimation(spent model.WideJ) (FixedIceHeatV3, error) {
	return h.pay(spent, h.CoolingJ())
}

// ExchangeSnow is the signed energy entering supported snow; an equal
// reverse credit stays in this exact active surface. Call it before PayMelt.
func (h FixedIceHeatV3) ExchangeSnow(toSnow model.WideJ) (FixedIceHeatV3, error) {
	if toSnow.High >= 0 {
		return h.pay(toSnow, h.CoolingJ())
	}
	delta, err := model.NegateWideJ(toSnow)
	if err != nil {
		return FixedIceHeatV3{}, err
	}
	h.state, err = model.AddWideJ(h.state, delta)
	return h, err
}

func (h FixedIceHeatV3) PayMelt(spent model.WideJ) (FixedIceHeatV3, error) {
	return h.pay(spent, h.MeltJ())
}

func (h FixedIceHeatV3) pay(spent, allowance model.WideJ) (FixedIceHeatV3, error) {
	if h.Support.AreaM2 <= 0 || spent.High < 0 || spent.BigInt().Cmp(allowance.BigInt()) > 0 {
		return FixedIceHeatV3{}, fmt.Errorf("heat V3-A: fixed surface %d cannot pay its phase or conductive cost", h.Support.ID)
	}
	var err error
	h.state, err = model.WideJFromBig(new(big.Int).Sub(h.state.BigInt(), spent.BigInt()))
	return h, err
}
