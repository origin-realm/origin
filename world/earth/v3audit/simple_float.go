package v3audit

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type simpleFloatOpening struct{ ice, snow int64 }

func (x *simpleStock) floatOpening() simpleFloatOpening {
	return simpleFloatOpening{x.core.mass[icePool].Int64(), x.core.mass[snowPool].Int64()}
}

// Recompute the local mechanical receipt independently, without calling the
// production rebalance, parcel codec or flotation helper. No thermal credit.
func simpleFlotation(s wetstep.Support, node int, id string, before simpleFloatOpening, x *simpleStock) (*wetstep.SimpleFlotationReceipt, error) {
	shift := x.core.mass[snowPool].Int64() - simpleDry(s, x)
	if shift <= 0 {
		return nil, nil
	}
	oldCold := new(big.Int).Set(&x.core.heat[snowPool])
	moved := simpleShare(oldCold, shift, x.core.mass[snowPool].Int64())
	x.core.mass[snowPool].Sub(&x.core.mass[snowPool], number(shift))
	x.core.heat[snowPool].Sub(&x.core.heat[snowPool], moved)
	x.detached.Add(&x.detached, number(shift))
	x.cold.Add(&x.cold, moved)
	proved := int64(0)
	if s.Class == wetstep.CertifiedOpen && x.core.mass[liquidPool].Sign() > 0 {
		lo, hi := min(s.AreaM2*900, x.core.mass[icePool].Int64()), min(s.AreaM2*900, before.ice)
		if hi > lo && (x.proved == 0 || lo <= x.hi && hi >= x.lo) {
			oldDry := min(before.snow, x.core.mass[snowPool].Int64()+shift)
			proved = min(shift, simpleShare(number(oldDry), hi-lo, hi).Int64())
			if proved > 0 {
				if x.proved == 0 {
					x.lo, x.hi = lo, hi
				} else {
					x.lo, x.hi = min(lo, x.lo), max(hi, x.hi)
				}
				if x.proved > math.MaxInt64-proved {
					return nil, fmt.Errorf("V3 simple audit: proved snow overflow")
				}
				x.proved += proved
			}
		}
	}
	cold, err := simpleWide(moved)
	if err != nil {
		return nil, err
	}
	return &wetstep.SimpleFlotationReceipt{Node: node, AfterPostingID: id, DetachedKg: shift, DetachedColdJ: cold, ProvedKg: proved, PatchLo: x.lo, PatchHi: x.hi}, nil
}
func takeSimpleFlotation(want *wetstep.SimpleFlotationReceipt, receipts []wetstep.SimpleFlotationReceipt, cursor *int) error {
	if want == nil {
		return nil
	}
	if *cursor >= len(receipts) {
		return fmt.Errorf("V3 simple audit: missing flotation after node=%d post=%s", want.Node, want.AfterPostingID)
	}
	got := receipts[*cursor]
	if got != *want {
		return fmt.Errorf("V3 simple audit: flotation node=%d post=%s got %+v want %+v", want.Node, want.AfterPostingID, got, *want)
	}
	(*cursor)++
	return nil
}
