package heat

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type V3OpenSnowReceipt struct {
	AcceptedKg, UnpaidKg         int64
	IncomingSensibleJ, MeltHeatJ model.WideJ
	Posts                        []wetstep.Posting // All or none must be committed before debiting the solid donor.
}

// QuoteOpenSnowMeltV3 receives real solid kg with its cold content and quotes
// immediate melt only on a nonempty, exposed liquid facet. The liquid pays
// from its sensible stock strictly above the fixed marine freezing reference.
// Unpaid snow remains at the upstream donor: it neither turns into salt ice
// nor disappears. An already cooled wet stock must be passed to another quote.
func QuoteOpenSnowMeltV3(receiptID string, node int, support wetstep.Support, stock wetstep.NodeStock, openArea, mass int64, solidSensibleJ model.WideJ) (V3OpenSnowReceipt, error) {
	out := V3OpenSnowReceipt{UnpaidKg: mass}
	if receiptID == "" || node < 0 || support.AreaM2 < 1 || support.AreaM2 > math.MaxInt64/int64(v2FullIceKgM2) ||
		openArea < 0 || openArea > support.AreaM2 || mass < 0 || solidSensibleJ.High >= 0 && solidSensibleJ != (model.WideJ{}) ||
		mass == 0 && solidSensibleJ != (model.WideJ{}) {
		return V3OpenSnowReceipt{}, fmt.Errorf("heat V3: invalid open-water snowfall quote")
	}
	if _, err := dynamicsea.Diagnose(stock.Column); err != nil {
		return V3OpenSnowReceipt{}, err
	}
	if _, err := dynamicsea.Diagnose(dynamicsea.Column{IceKg: mass, IceSensibleJ: solidSensibleJ}); err != nil {
		return V3OpenSnowReceipt{}, err
	}
	if support.Class == wetstep.UnderFixedShelf || openArea == 0 || mass == 0 || stock.Column.LiquidKg == 0 {
		return out, nil
	}
	const fullCover = int64(v2FullIceKgM2)
	exposedNumerator := max(0, support.AreaM2*fullCover-stock.Column.IceKg)
	if openArea > exposedNumerator/fullCover {
		return V3OpenSnowReceipt{}, fmt.Errorf("heat V3: snowfall contact exceeds open liquid exposure")
	}
	threshold, err := freesurface.SensibleAtTemperature(stock.Column.LiquidKg, seawaterFreezingMK)
	if err != nil {
		return V3OpenSnowReceipt{}, err
	}
	grant := new(big.Int).Sub(stock.Column.LiquidSensibleJ.BigInt(), threshold.BigInt())
	if grant.Sign() <= 0 {
		return out, nil
	}
	grant.Mul(grant, big.NewInt(openArea)).Quo(grant, big.NewInt(support.AreaM2))
	trial := func(kg int64) (cold, cost *big.Int) {
		cold = new(big.Int).Mul(solidSensibleJ.BigInt(), big.NewInt(kg))
		cold.Quo(cold, big.NewInt(mass))
		cost = new(big.Int).Mul(big.NewInt(kg), big.NewInt(model.FusionJPerKg))
		return cold, cost.Sub(cost, cold)
	}
	lo, hi := int64(0), min(mass, math.MaxInt64-stock.Column.LiquidKg)
	for lo < hi {
		d := hi - lo
		mid := lo + d/2 + d%2
		_, cost := trial(mid)
		if cost.Cmp(grant) <= 0 {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return out, nil
	}
	cold, cost := trial(lo)
	out.AcceptedKg, out.UnpaidKg = lo, mass-lo
	out.IncomingSensibleJ, err = model.WideJFromBig(cold)
	if err != nil {
		return V3OpenSnowReceipt{}, err
	}
	out.MeltHeatJ, err = model.WideJFromBig(cost)
	if err != nil {
		return V3OpenSnowReceipt{}, err
	}
	debit, err := model.NegateWideJ(out.MeltHeatJ)
	if err != nil {
		return V3OpenSnowReceipt{}, err
	}
	out.Posts = []wetstep.Posting{
		{ReceiptID: receiptID + ":heat", Node: node, Kind: wetstep.HeatOnly, LiquidSensibleJ: debit, CounterpartHIntoNodeJ: debit},
		{ReceiptID: receiptID + ":liquid", Node: node, Kind: wetstep.OpenSnowMelt, SurfaceSupportM2: openArea, LiquidKg: lo,
			IncomingSnowSensibleJ: out.IncomingSensibleJ, MeltHeatIntoNodeJ: out.MeltHeatJ},
	}
	return out, nil
}
