package heat

import (
	"math"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/model"
)

type dailyLedger struct {
	area              int64
	state             [reservoirCount]model.Energy
	absorbed          model.Energy
	outgoing          model.Energy
	err               error
	observed          *DryExchangeTermsV3
	observingSensible bool
}

func unpack(h model.HeatState) [reservoirCount]model.Energy {
	return [reservoirCount]model.Energy{h.Air, h.Land, h.Ice, h.Sea}
}

func pack(h [reservoirCount]model.Energy) model.HeatState {
	return model.HeatState{Air: h[air], Land: h[land], Ice: h[ice], Sea: h[sea]}
}

// Round a physical flux or threshold to whole-cell joules. Keep the area
// quotient and fractional-area product separate: multiplying first would
// round off most of the low-order bits at planetary scales. The physical
// calculation is float64; all addition and exchange after conversion are
// exact integer joules, not a residual computed from the day-end inventory.
func amount(density float64, area int64) model.Energy {
	whole := math.Floor(density)
	rem := int64(math.Round((density - whole) * float64(area)))
	if rem == area {
		return model.Energy{Jm2: int64(whole) + 1}
	}
	return model.Energy{Jm2: int64(whole), RemJ: rem}
}

// Thresholds use exact known tile m², capacity per tile m² and millikelvin.
// Convert the integer millijoule product to the nearest represented joule.
// The input bounds in geometryFor keep the first quotient and the final
// whole-cell remainder within their respective integer widths.
func amountAtMK(tileArea, capacityPerM2, temperatureMK, area int64) model.Energy {
	high, low := bits.Mul64(uint64(tileArea), uint64(capacityPerM2*temperatureMK))
	quot, rem := bits.Div64(high, low, uint64(area))
	wholeJ := int64(quot / 1000)
	remJ := (int64(quot%1000)*area + int64(rem) + 500) / 1000
	if remJ == area {
		return model.Energy{Jm2: wholeJ + 1}
	}
	return model.Energy{Jm2: wholeJ, RemJ: remJ}
}

func opposite(value model.Energy, area int64) model.Energy {
	if value.RemJ == 0 {
		return model.Energy{Jm2: -value.Jm2}
	}
	return model.Energy{Jm2: -value.Jm2 - 1, RemJ: area - value.RemJ}
}

func (l *dailyLedger) add(store *model.Energy, delta model.Energy) {
	if l.err == nil && delta != (model.Energy{}) {
		*store, l.err = model.AddEnergy(*store, delta, l.area)
	}
}

func (l *dailyLedger) credit(recipient int, flux model.Energy) {
	l.add(&l.state[recipient], flux)
	l.add(&l.absorbed, flux)
}

func (l *dailyLedger) escape(donor int, density float64) {
	flux := amount(density, l.area)
	l.add(&l.outgoing, flux)
	l.add(&l.state[donor], opposite(flux, l.area))
}

func (l *dailyLedger) exchange(donor, recipient int, density float64) {
	flux := amount(density, l.area)
	l.add(&l.state[donor], opposite(flux, l.area))
	l.add(&l.state[recipient], flux)
	if o := l.observed; o != nil && o.Captured && recipient == air && (donor == land || donor == ice) {
		var dst *model.Energy
		switch {
		case donor == land && l.observingSensible:
			dst = &o.SensibleLandIntoAir
		case donor == ice && l.observingSensible:
			dst = &o.SensibleFixedIntoAir
		case donor == land:
			dst = &o.LWLandIntoAir
		default:
			dst = &o.LWFixedIntoAir
		}
		recorded, err := model.AddEnergy(*dst, flux, l.area)
		if err != nil {
			// Unavailable observation is not a physical settlement error.
			*o = DryExchangeTermsV3{}
		} else {
			*dst = recorded
		}
	}
}

func nonnegativeDifference(left, right model.Energy, area int64) (model.Energy, error) {
	if left.Jm2 < right.Jm2 || (left.Jm2 == right.Jm2 && left.RemJ <= right.RemJ) {
		return model.Energy{}, nil
	}
	return model.AddEnergy(left, opposite(right, area), area)
}

// splitIceAllowance distributes one nonnegative shared-ice budget by the
// actual area of each ice surface. The land portion rounds down to whole
// joules; the complementary fixed nonland portion gets the remainder.
func splitIceAllowance(value model.Energy, landArea, iceArea, cellArea int64) (model.Energy, model.Energy, error) {
	if landArea == 0 {
		return model.Energy{}, value, nil
	}
	if landArea == iceArea {
		return value, model.Energy{}, nil
	}
	high, low := bits.Mul64(uint64(value.Jm2), uint64(cellArea))
	low, carry := bits.Add64(low, uint64(value.RemJ), 0)
	// Allowance per m² of actual ice is bounded by its thermal capacity
	// times the supported temperature range (2×10⁹ J/m², well within 64 bits).
	perIceM2, rem := bits.Div64(high+carry, low, uint64(iceArea))
	land, err := model.EnergyProduct(int64(perIceM2), landArea, cellArea)
	if err != nil {
		return model.Energy{}, model.Energy{}, err
	}
	high, low = bits.Mul64(rem, uint64(landArea))
	landRem, _ := bits.Div64(high, low, uint64(iceArea))
	land, err = model.AddEnergy(land, model.Energy{RemJ: int64(landRem)}, cellArea)
	if err != nil {
		return model.Energy{}, model.Energy{}, err
	}
	nonland, err := model.AddEnergy(value, opposite(land, cellArea), cellArea)
	return land, nonland, err
}

func (g geometry) waterBounds(state [reservoirCount]model.Energy) (model.WaterHeatBounds, error) {
	var bound model.WaterHeatBounds
	for _, tile := range [...]struct {
		index              int
		capacity, freezing int64
		melt, cooling      *model.Energy
	}{
		{land, groundCapacity, freshwaterFreezingMK, &bound.LandMelt, &bound.LandCooling},
		{ice, iceCapacity, freshwaterFreezingMK, &bound.IceMelt, &bound.IceCooling},
		{sea, seaCapacity, seawaterFreezingMK, &bound.SeaMelt, &bound.SeaCooling},
	} {
		if g.fraction[tile.index] == 0 {
			continue
		}
		h := state[tile.index]
		freeze := amountAtMK(g.tileArea[tile.index], tile.capacity, tile.freezing, g.area)
		floor := amountAtMK(g.tileArea[tile.index], tile.capacity, minimumCoolingMK, g.area)
		var err error
		*tile.melt, err = nonnegativeDifference(h, freeze, g.area)
		if err != nil {
			return model.WaterHeatBounds{}, err
		}
		*tile.cooling, err = nonnegativeDifference(h, floor, g.area)
		if err != nil {
			return model.WaterHeatBounds{}, err
		}
		if tile.index == ice {
			*tile.melt, bound.NonLandIceMelt, err = splitIceAllowance(*tile.melt, g.iceLandArea, g.tileArea[ice], g.area)
			if err != nil {
				return model.WaterHeatBounds{}, err
			}
			*tile.cooling, bound.NonLandIceCooling, err = splitIceAllowance(*tile.cooling, g.iceLandArea, g.tileArea[ice], g.area)
			if err != nil {
				return model.WaterHeatBounds{}, err
			}
		}
		if tile.index == sea {
			bound.SeaFreeze, err = nonnegativeDifference(freeze, h, g.area)
			if err != nil {
				return model.WaterHeatBounds{}, err
			}
		}
	}
	return bound, nil
}
