package v3audit

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// CheckQuote checks the uncommittable local preview from the pristine cut.
// It does not turn that preview into permission to debit an upstream source.
func (a *WetAuditor) CheckQuote(before wetstep.State, submitted []wetstep.Posting, quote wetstep.SourceQuote) error {
	if err := a.checkState(before); err != nil {
		return err
	}
	stocks, _, err := a.applyPosts(before, submitted, quote.Postings)
	if err != nil {
		return err
	}
	if len(quote.Nodes) != len(stocks) {
		return fmt.Errorf("V3 audit: source quote changed node count")
	}
	for i, n := range quote.Nodes {
		got := stockPools(n)
		if err := comparePools(fmt.Sprintf("source quote node %d", i), &got, &stocks[i]); err != nil {
			return err
		}
	}
	return nil
}

func (a *WetAuditor) applyPosts(before wetstep.State, posts []wetstep.Posting, receipts []wetstep.PostingReceipt) ([]pools, []pools, error) {
	if len(posts) != len(receipts) {
		return nil, nil, fmt.Errorf("V3 audit: submitted/acknowledged posting counts differ")
	}
	stock, boundary := make([]pools, len(a.nodes)), make([]pools, len(a.nodes))
	for i, n := range before.Nodes {
		stock[i] = stockPools(n)
	}
	seen := make(map[string]bool, len(posts))
	for i, p := range posts {
		r := receipts[i]
		if p.ReceiptID == "" || seen[p.ReceiptID] {
			return nil, nil, fmt.Errorf("V3 audit: duplicate or absent posting ID at %d", i)
		}
		seen[p.ReceiptID] = true
		if r.Posting != p {
			return nil, nil, fmt.Errorf("V3 audit: full posting/order changed at %s", p.ReceiptID)
		}
		if err := validatePost(p); err != nil {
			return nil, nil, err
		}
		routed := p.Kind == wetstep.Runoff || p.Kind == wetstep.ShelfDrain || p.Kind == wetstep.CalvedIceberg
		accept := true
		if p.Node < 0 || p.Node >= len(stock) {
			if !routed {
				return nil, nil, fmt.Errorf("V3 audit: local posting %s lacks a real wet node", p.ReceiptID)
			}
			accept = false
		} else {
			n := a.nodes[p.Node]
			if routed {
				accept = a.matchesRoute(p)
			} else if n.Class == wetstep.UnderFixedShelf && p.Kind != wetstep.HeatOnly {
				return nil, nil, fmt.Errorf("V3 audit: local atmospheric/phase posting %s falls through fixed cover", p.ReceiptID)
			}
			if accept && (p.Kind == wetstep.Snow || p.Kind == wetstep.Frost || p.Kind == wetstep.OpenSnowMelt) {
				if p.SurfaceSupportM2 <= 0 || p.SurfaceSupportM2 > n.AreaM2 {
					return nil, nil, fmt.Errorf("V3 audit: posting %s lacks real exposure", p.ReceiptID)
				}
				if p.Kind != wetstep.OpenSnowMelt && stock[p.Node].mass[icePool].Sign() == 0 {
					accept = false
				}
			}
		}
		if r.Accepted != accept || (accept && r.Reason != "") || (!accept && r.Reason == "") {
			return nil, nil, fmt.Errorf("V3 audit: independently reconstructed acceptance differs at %s", p.ReceiptID)
		}
		if !accept {
			continue
		}
		delta := postingPools(p)
		// Vapor takes its exact proportional sensible parcel, not a free
		// withdrawal from another phase or an invented reference-temperature mass.
		pool := -1
		switch p.Kind {
		case wetstep.LiquidEvaporation:
			pool = liquidPool
		case wetstep.IceSublimation:
			pool = icePool
		case wetstep.SnowSublimation:
			pool = snowPool
		}
		if pool >= 0 {
			if negative(&delta.mass[pool]).Cmp(&stock[p.Node].mass[pool]) > 0 {
				return nil, nil, fmt.Errorf("V3 audit: %s exceeds opening source stock", p.ReceiptID)
			}
			want := new(big.Int).Mul(&stock[p.Node].heat[pool], &delta.mass[pool])
			want.Quo(want, &stock[p.Node].mass[pool])
			if err := same(p.ReceiptID+" withdrawn sensible parcel", &delta.heat[pool], want); err != nil {
				return nil, nil, err
			}
		}
		stock[p.Node].add(&delta)
		boundary[p.Node].add(&delta)
		if err := validatePools(a.nodes[p.Node], &stock[p.Node]); err != nil {
			return nil, nil, fmt.Errorf("V3 audit after %s: %w", p.ReceiptID, err)
		}
	}
	return stock, boundary, nil
}

func (a *WetAuditor) matchesRoute(p wetstep.Posting) bool {
	binding, ok := a.routes[p.SupportEvidenceID]
	return ok && binding.SourceSurfaceID == p.SourceSurfaceID && binding.WetNodeID == p.Node &&
		binding.Kind == p.Kind && binding.LocalRunoffOnly == p.LocalRunoffOnly
}

func validatePost(p wetstep.Posting) error {
	if (p.LocalRunoffOnly || strings.HasPrefix(p.SupportEvidenceID, localRunoffPrefix)) &&
		p.Kind != wetstep.Runoff && p.Kind != wetstep.ShelfDrain && p.Kind != wetstep.CalvedIceberg {
		return fmt.Errorf("V3 audit: local runoff route cannot authorize posting %s of type %q", p.ReceiptID, p.Kind)
	}
	l, i, s, b := p.LiquidKg, p.IceKg, p.FloatingSnowKg, p.IcebergKg
	valid := false
	switch p.Kind {
	case wetstep.Rain, wetstep.Dew, wetstep.Runoff, wetstep.ShelfDrain:
		valid = l > 0 && i == 0 && s == 0 && b == 0
	case wetstep.Snow, wetstep.Frost:
		valid = s > 0 && l == 0 && i == 0 && b == 0
	case wetstep.LiquidEvaporation:
		valid = l < 0 && i == 0 && s == 0 && b == 0
	case wetstep.IceSublimation:
		valid = i < 0 && l == 0 && s == 0 && b == 0
	case wetstep.SnowSublimation:
		valid = s < 0 && l == 0 && i == 0 && b == 0
	case wetstep.FloatingSnowMelt:
		valid = l > 0 && s != math.MinInt64 && l == -s && i == 0 && b == 0
	case wetstep.OpenSnowMelt:
		valid = l > 0 && i == 0 && s == 0 && b == 0
	case wetstep.CalvedIceberg:
		valid = b > 0 && l == 0 && i == 0 && s == 0
	case wetstep.HeatOnly:
		valid = l == 0 && i == 0 && s == 0 && b == 0
	case wetstep.PaidPhase:
		valid = l != 0 && l != math.MinInt64 && l == -i && s == 0 && b == 0
	}
	if !valid {
		return fmt.Errorf("V3 audit: posting %s does not match physical kind %q", p.ReceiptID, p.Kind)
	}
	mass, heat := wetPostingAmounts(p)
	if p.Kind != wetstep.HeatOnly {
		for k := range mass {
			if mass[k] == 0 && heat[k] != (model.WideJ{}) {
				return fmt.Errorf("V3 audit: posting %s heats unrelated %s", p.ReceiptID, poolNames[k])
			}
		}
	}
	incoming, melt := p.IncomingSnowSensibleJ, p.MeltHeatIntoNodeJ
	if p.Kind == wetstep.OpenSnowMelt {
		hi, lo := wetWordMagnitude(incoming)
		if incoming.High >= 0 && incoming != (model.WideJ{}) ||
			!wetPositiveAbsolute(l, hi, lo, uint64(iceCp*referenceMK), 1000) || melt.High < 0 {
			return fmt.Errorf("V3 audit: open snowfall %s has invalid incoming cold/payment", p.ReceiptID)
		}
		value, ok := terrainCompactHeat(incoming, wetLatentWord(l), true)
		if ok {
			value, ok = terrainCompactHeat(value, melt, false)
		}
		if !ok || heat[liquidPool] != value {
			want := sum(joules(incoming), negative(multiply(l, latentFusion)), joules(melt))
			if err := same(p.ReceiptID+" immediate snow melt", joules(heat[liquidPool]), want); err != nil {
				return err
			}
		}
	} else if incoming != (model.WideJ{}) || melt != (model.WideJ{}) {
		return fmt.Errorf("V3 audit: %s smuggles an unrelated snowfall melt payment", p.ReceiptID)
	}
	// The kind check allows at most one nonzero solid mass. The signed word
	// sum is exact when it fits; use the original unbounded sum otherwise
	// (including canceling terms whose intermediate sum overflowed).
	total, ok := wetPostingEnthalpy(heat, i+s+b)
	if ok && total == p.CounterpartHIntoNodeJ {
		return nil
	}
	delta := postingPools(p)
	return same(p.ReceiptID+" counterpart enthalpy", joules(p.CounterpartHIntoNodeJ), delta.enthalpy())
}

func wetPostingAmounts(p wetstep.Posting) ([4]int64, [4]model.WideJ) {
	return [4]int64{p.LiquidKg, p.IceKg, p.FloatingSnowKg, p.IcebergKg},
		[4]model.WideJ{p.LiquidSensibleJ, p.IceSensibleJ, p.FloatingSnowSensibleJ, p.IcebergSensibleJ}
}

func wetLatentWord(kg int64) model.WideJ {
	magnitude := uint64(kg)
	if kg < 0 {
		magnitude = 0 - magnitude
	}
	hi, lo := bits.Mul64(magnitude, uint64(latentFusion))
	if kg < 0 {
		var borrow uint64
		lo, borrow = bits.Sub64(0, lo, 0)
		hi, _ = bits.Sub64(0, hi, borrow)
	}
	return model.WideJ{High: int64(hi), Low: lo}
}

func wetPostingEnthalpy(heat [4]model.WideJ, solidKg int64) (model.WideJ, bool) {
	total := heat[liquidPool]
	for i := icePool; i <= icebergPool; i++ {
		if heat[i] == (model.WideJ{}) {
			continue
		}
		var ok bool
		total, ok = terrainCompactHeat(total, heat[i], false)
		if !ok {
			return model.WideJ{}, false
		}
	}
	return terrainCompactHeat(total, wetLatentWord(solidKg), true)
}

func (x *pools) addPosting(mass [4]int64, heat [4]model.WideJ, boundary *pools) {
	// The posting's serialized fields need at most 128 bits. Use one local
	// scratch word buffer, while the actual audit state stays unbounded.
	var words [4]big.Word
	var delta big.Int
	delta.SetBits(words[:0])
	for i := range mass {
		if mass[i] != 0 {
			delta.SetInt64(mass[i])
			x.mass[i].Add(&x.mass[i], &delta)
			if boundary != nil {
				boundary.mass[i].Add(&boundary.mass[i], &delta)
			}
		}
		if heat[i] != (model.WideJ{}) {
			setJoules(&delta, heat[i])
			x.heat[i].Add(&x.heat[i], &delta)
			if boundary != nil {
				boundary.heat[i].Add(&boundary.heat[i], &delta)
			}
		}
	}
}
