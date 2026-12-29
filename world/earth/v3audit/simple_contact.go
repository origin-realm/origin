package v3audit

import (
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type simpleParcel struct {
	mass int64
	cold big.Int
}

func simpleFresh(posts []wetstep.PostingReceipt, n int) ([]simpleParcel, error) {
	fresh := make([]simpleParcel, n)
	for _, p := range posts {
		if p.Accepted && p.Kind == wetstep.CalvedIceberg {
			if p.Node < 0 || p.Node >= n || p.IcebergKg <= 0 || p.IcebergKg > math.MaxInt64-fresh[p.Node].mass {
				return nil, fmt.Errorf("V3 simple audit: actual calving overflows its real receiver")
			}
			fresh[p.Node].mass += p.IcebergKg
			fresh[p.Node].cold.Add(&fresh[p.Node].cold, joules(p.IcebergSensibleJ))
		}
	}
	return fresh, nil
}

func simpleContactWarm(s wetstep.Support, x *simpleStock, g wetstep.SimpleContactGrant) *big.Int {
	if x.core.heat[liquidPool].Sign() <= 0 {
		return new(big.Int)
	}
	fraction := new(big.Rat).SetFrac64(g.PatchHi-g.PatchLo, s.AreaM2*900)
	reachable := new(big.Rat).SetFrac64(min(g.ReachableLiquidKg, x.core.mass[liquidPool].Int64()), x.core.mass[liquidPool].Int64())
	if reachable.Cmp(fraction) < 0 {
		fraction = reachable
	}
	q := new(big.Int).Mul(&x.core.heat[liquidPool], fraction.Num())
	q.Quo(q, fraction.Denom())
	if q.Cmp(joules(g.HeatJ)) > 0 {
		q.Set(joules(g.HeatJ))
	}
	return q
}

// Compute the greatest whole payable kg from THIS named source. The nested
// selected/removed cold quotients intentionally preserve the authored parcel
// rounding; the unused fraction stays in its own source, never as new heat.
func simplePayContact(x *simpleStock, selected int64, selectedCold, grant *big.Int) (int64, *big.Int, *big.Int) {
	maximum := min(selected, math.MaxInt64-x.core.mass[liquidPool].Int64())
	if maximum <= 0 || grant.Sign() <= 0 {
		return 0, new(big.Int), new(big.Int)
	}
	trial := func(k int64) (*big.Int, *big.Int) {
		removed := simpleShare(selectedCold, k, selected)
		return removed, difference(multiply(k, latentFusion), removed)
	}
	lo, hi := int64(0), maximum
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
	removed, cost := trial(lo)
	x.core.mass[liquidPool].Add(&x.core.mass[liquidPool], number(lo))
	x.core.heat[liquidPool].Sub(&x.core.heat[liquidPool], cost)
	return lo, removed, cost
}

func (a *WetAuditor) applySimpleContacts(stocks []simpleStock, posts []wetstep.PostingReceipt, grants []wetstep.SimpleContactGrant, actual []wetstep.SimplePhaseReceipt, deferred []wetstep.DeferredSimpleContact) error {
	fresh, err := simpleFresh(posts, len(stocks))
	if err != nil {
		return err
	}
	if len(grants) == 0 {
		if len(actual) != 0 || len(deferred) != 0 {
			return fmt.Errorf("V3 simple audit: extra/unordered melt or deferred contact receipts")
		}
		return nil
	}
	firstSnow := make(map[int]string)
	// Independently reconstruct the cumulative paid-snow and offered-heat
	// cuts. For each interval the available budget is the increment of
	// max(0, cumulative iceberg grants - actual full-day snow debit).
	priority := make(map[int]*big.Int)
	offered := make(map[int]*big.Int)
	paid := make(map[string]int, len(posts))
	for i, p := range posts {
		paid[p.ReceiptID] = i
		if p.Accepted && p.Kind == wetstep.OpenSnowMelt {
			if p.Node < 0 || p.Node >= len(a.nodes) {
				return fmt.Errorf("V3 simple audit: competing snow off the wet graph")
			}
			if a.nodes[p.Node].IcebergAfterSnow {
				id := strings.TrimSuffix(p.ReceiptID, ":liquid") + ":heat"
				at, present := paid[id]
				if !present || at+1 != i || !strings.HasSuffix(p.ReceiptID, ":liquid") {
					return fmt.Errorf("V3 simple audit: missing actual snow debit")
				}
				src := posts[at]
				cost := negative(joules(src.LiquidSensibleJ))
				if !src.Accepted || src.Node != p.Node || src.SourceSurfaceID != p.SourceSurfaceID || src.Kind != wetstep.HeatOnly ||
					src.CounterpartHIntoNodeJ != src.LiquidSensibleJ || cost.Sign() <= 0 || cost.Cmp(joules(p.MeltHeatIntoNodeJ)) != 0 {
					return fmt.Errorf("V3 simple audit: competing snow used another heat payment")
				}
				if priority[p.Node] == nil {
					priority[p.Node] = new(big.Int)
					offered[p.Node] = new(big.Int)
				}
				priority[p.Node].Add(priority[p.Node], cost)
			}
			if firstSnow[p.Node] == "" {
				firstSnow[p.Node] = p.ReceiptID
			}
		}
	}
	last := make(map[int]int64)
	lastJournal := make(map[int]int)
	ids := make(map[string]bool)
	heatUsed := make(map[string]bool)
	at, dt := 0, 0
	for _, g := range grants {
		if g.Node < 0 || g.Node >= len(stocks) || g.ID == "" || ids[g.ID] || g.StartSecond < 0 || g.StartSecond < last[g.Node] || g.Seconds != 10800 || g.StartSecond%10800 != 0 || g.StartSecond > 86400-10800 || g.Kind < wetstep.SimpleDetachedContact || g.Kind > wetstep.SimpleIcebergContact || g.ReachableLiquidKg <= 0 || g.OpeningSolidKg <= 0 || joules(g.HeatJ).Sign() <= 0 {
			return fmt.Errorf("V3 simple audit: invalid/reused contact %q", g.ID)
		}
		support := a.nodes[g.Node]
		if support.Class != wetstep.CertifiedOpen || g.PatchLo < 0 || g.PatchHi <= g.PatchLo || g.PatchHi > support.AreaM2*900 {
			return fmt.Errorf("V3 simple audit: contact %q has no actual certified exposed support", g.ID)
		}
		ids[g.ID] = true
		last[g.Node] = g.StartSecond + g.Seconds
		sourceIndex, ok := paid[g.HeatReceiptID]
		var source wetstep.PostingReceipt
		if ok {
			source = posts[sourceIndex]
		}
		if g.HeatReceiptID == "" || heatUsed[g.HeatReceiptID] || g.FirstPostingIndex < lastJournal[g.Node] || g.EndPostingIndex <= g.FirstPostingIndex || !ok || !source.Accepted || source.Node != g.Node || source.Kind != wetstep.HeatOnly || source.LiquidKg != 0 || source.IceKg != 0 || source.FloatingSnowKg != 0 || source.IcebergKg != 0 || source.IceSensibleJ != (model.WideJ{}) || source.FloatingSnowSensibleJ != (model.WideJ{}) || source.IcebergSensibleJ != (model.WideJ{}) || source.IncomingSnowSensibleJ != (model.WideJ{}) || source.MeltHeatIntoNodeJ != (model.WideJ{}) || source.CounterpartHIntoNodeJ != source.LiquidSensibleJ || source.SupportEvidenceID != fmt.Sprintf("thermal-open:%d:%d", g.Node, g.StartSecond) || source.ReceiptID != fmt.Sprintf("thermal:%d:%d", g.Node, g.EndPostingIndex-1) || joules(source.LiquidSensibleJ).Sign() <= 0 || joules(g.HeatJ).Cmp(joules(source.LiquidSensibleJ)) > 0 {
			return fmt.Errorf("V3 simple audit: contact %q did not rent its unique actually paid open-liquid thermal post", g.ID)
		}
		// The full thermal-source checker additionally authenticates the ORIGINAL
		// per-node journal interval, the real before/after geometry and exact share.
		heatUsed[g.HeatReceiptID] = true
		lastJournal[g.Node] = g.EndPostingIndex
		payment := g
		reason := firstSnow[g.Node]
		if reason != "" && support.IcebergAfterSnow && g.Kind == wetstep.SimpleIcebergContact {
			total := offered[g.Node]
			prior := difference(total, priority[g.Node])
			if prior.Sign() < 0 {
				prior.SetUint64(0)
			}
			total.Add(total, joules(g.HeatJ))
			available := difference(difference(total, priority[g.Node]), prior)
			if available.Sign() > 0 {
				value, err := simpleWide(available)
				if err != nil {
					return err
				}
				payment.HeatJ = value
				reason = ""
			}
		}
		if reason != "" {
			want := wetstep.DeferredSimpleContact{Contact: g, Reason: "same-node-open-snow-melt", OpenSnowMeltReceiptID: reason}
			if dt >= len(deferred) || deferred[dt] != want {
				return fmt.Errorf("V3 simple audit: contact %q did not retain its actual same-node snow payer deferral", g.ID)
			}
			dt++
			continue
		}
		x := &stocks[g.Node]
		if x.core.mass[liquidPool].Sign() == 0 {
			continue
		}
		cover := min(support.AreaM2*900, x.core.mass[icePool].Int64())
		r := wetstep.SimplePhaseReceipt{Node: g.Node, Contact: g}
		old := x.clone()
		switch g.Kind {
		case wetstep.SimpleDetachedContact:
			lo, hi := max(cover, x.lo), x.hi
			if x.proved == 0 || g.PatchLo < lo || g.PatchHi > hi {
				continue
			}
			selected := min(g.OpeningSolidKg, simpleShare(number(x.proved), g.PatchHi-g.PatchLo, hi-x.lo).Int64())
			cold := simpleShare(&x.cold, selected, x.detached.Int64())
			kg, removed, cost := simplePayContact(x, selected, cold, simpleContactWarm(support, x, payment))
			x.detached.Sub(&x.detached, number(kg))
			x.cold.Sub(&x.cold, removed)
			x.proved -= kg
			if x.proved == 0 {
				x.lo, x.hi = 0, 0
			}
			r.SnowMeltKg = kg
			r.SnowHeatJ, err = simpleWide(cost)
		case wetstep.SimpleIcebergContact:
			if g.PatchLo < cover {
				continue
			}
			older := x.core.mass[icebergPool].Int64() - fresh[g.Node].mass
			if older < 0 {
				return fmt.Errorf("V3 simple audit: new calving was melted on its arrival day")
			}
			selected := min(older, g.OpeningSolidKg)
			oldCold := difference(&x.core.heat[icebergPool], &fresh[g.Node].cold)
			var cold *big.Int
			if selected == 0 {
				cold = new(big.Int)
			} else {
				cold = simpleShare(oldCold, selected, older)
			}
			kg, removed, cost := simplePayContact(x, selected, cold, simpleContactWarm(support, x, payment))
			x.core.mass[icebergPool].Sub(&x.core.mass[icebergPool], number(kg))
			x.core.heat[icebergPool].Sub(&x.core.heat[icebergPool], removed)
			r.IcebergMeltKg = kg
			r.IcebergHeatJ, err = simpleWide(cost)
		}
		if err != nil {
			return err
		}
		if at >= len(actual) || actual[at] != r {
			return fmt.Errorf("V3 simple audit: contact %q actual melt receipt differs: expected %+v", g.ID, r)
		}
		at++
		if err := same("contact water", x.water(), old.water()); err != nil {
			return err
		}
		if err := same("contact sensible+phase enthalpy", x.enthalpy(), old.enthalpy()); err != nil {
			return err
		}
		if err := validateSimple(support, x); err != nil {
			return err
		}
	}
	if at != len(actual) || dt != len(deferred) {
		return fmt.Errorf("V3 simple audit: extra/unordered melt or deferred contact receipts")
	}
	return nil
}
