package v3audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

func (a *WetAuditor) applySimplePosts(before wetstep.State, posts []wetstep.Posting, receipts []wetstep.PostingReceipt, flotation []wetstep.SimpleFlotationReceipt, recordBoundary bool) ([]simpleStock, []simpleStock, int, error) {
	if len(posts) != len(receipts) {
		return nil, nil, 0, fmt.Errorf("V3 simple audit: submitted/acknowledged posting counts differ")
	}
	stocks := make([]simpleStock, len(a.nodes))
	var boundary []simpleStock
	if recordBoundary {
		boundary = make([]simpleStock, len(a.nodes))
	}
	for i, n := range before.Nodes {
		stocks[i] = simpleStockOf(n)
	}
	cursor := 0
	seen := make(map[string]bool, len(posts))
	for i, p := range posts {
		r := receipts[i]
		if p.ReceiptID == "" || seen[p.ReceiptID] || r.Posting != p {
			return nil, nil, cursor, fmt.Errorf("V3 simple audit: missing/duplicate/reordered actual posting at index %d", i)
		}
		seen[p.ReceiptID] = true
		if err := validatePost(p); err != nil {
			return nil, nil, cursor, err
		}
		routed := p.Kind == wetstep.Runoff || p.Kind == wetstep.ShelfDrain || p.Kind == wetstep.CalvedIceberg
		accept := true
		if p.Node < 0 || p.Node >= len(stocks) {
			if !routed {
				return nil, nil, cursor, fmt.Errorf("V3 simple audit: local posting %s has no real node", p.ReceiptID)
			}
			accept = false
		} else {
			support := a.nodes[p.Node]
			if routed {
				accept = a.matchesRoute(p)
			} else if support.Class == wetstep.UnderFixedShelf && p.Kind != wetstep.HeatOnly {
				return nil, nil, cursor, fmt.Errorf("V3 simple audit: local posting %s fell through fixed cover", p.ReceiptID)
			}
			if accept && (p.Kind == wetstep.Snow || p.Kind == wetstep.Frost || p.Kind == wetstep.OpenSnowMelt) {
				if p.SurfaceSupportM2 <= 0 || p.SurfaceSupportM2 > support.AreaM2 {
					return nil, nil, cursor, fmt.Errorf("V3 simple audit: posting %s lacks actual exposure", p.ReceiptID)
				}
				if p.Kind != wetstep.OpenSnowMelt && stocks[p.Node].core.mass[icePool].Sign() == 0 {
					accept = false
				}
			}
		}
		if r.Accepted != accept || accept && r.Reason != "" || !accept && r.Reason == "" {
			return nil, nil, cursor, fmt.Errorf("V3 simple audit: independently reconstructed acceptance differs at %s", p.ReceiptID)
		}
		if !accept {
			continue
		}
		x := &stocks[p.Node]
		prior := x.floatOpening()
		mass, heat := wetPostingAmounts(p)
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
			if err := simpleWithdrawnHeat(p.ReceiptID, mass[pool], heat[pool], &x.core.mass[pool], &x.core.heat[pool]); err != nil {
				return nil, nil, cursor, err
			}
		}
		var paid *pools
		if recordBoundary {
			paid = &boundary[p.Node].core
		}
		x.core.addPosting(mass, heat, paid)
		for k := range x.core.mass {
			if x.core.mass[k].Sign() < 0 || !x.core.mass[k].IsInt64() {
				return nil, nil, cursor, fmt.Errorf("V3 simple audit: node=%d post=%s invalid %s mass", p.Node, p.ReceiptID, poolNames[k])
			}
		}
		if p.IceKg != 0 || p.LiquidKg != 0 || p.FloatingSnowKg != 0 {
			want, err := simpleFlotation(a.nodes[p.Node], p.Node, p.ReceiptID, prior, x)
			if err != nil {
				return nil, nil, cursor, err
			}
			if err := takeSimpleFlotation(want, flotation, &cursor); err != nil {
				return nil, nil, cursor, err
			}
		}
		if err := validateSimple(a.nodes[p.Node], x); err != nil {
			return nil, nil, cursor, fmt.Errorf("V3 simple audit after node=%d post=%s: %w", p.Node, p.ReceiptID, err)
		}
	}
	return stocks, boundary, cursor, nil
}

func simpleWithdrawnHeat(id string, postedKg int64, postedJ model.WideJ, openingKg, openingJ *big.Int) error {
	taken := uint64(0) - uint64(postedKg) // handles a submitted MinInt64 debit
	if taken > uint64(openingKg.Int64()) {
		return fmt.Errorf("V3 simple audit: %s overdraws its actual source", id)
	}
	// The shared independent wide-word parcel division truncates toward zero
	// before reversing sign. Keep the exact bigint path for all errors.
	if opening, err := simpleWide(openingJ); err == nil {
		if parcel, fits := terrainCompactParcel(opening, int64(taken), openingKg.Int64()); fits {
			var zero model.WideJ
			if expected, fits := terrainCompactHeat(zero, parcel, true); fits && postedJ == expected {
				return nil
			}
		}
	}
	var want big.Int
	want.SetInt64(postedKg)
	want.Mul(openingJ, &want)
	want.Quo(&want, openingKg)
	return same(id+" actual withdrawn cold", joules(postedJ), &want)
}

// CheckQuoteSimple is an independent uncommittable source preview checker.
// It does not issue native receipts or accept a legacy scheme as Simple.
func (a *WetAuditor) CheckQuoteSimple(before wetstep.State, posts []wetstep.Posting, q wetstep.SourceQuote) error {
	if err := a.checkSimpleState(before); err != nil {
		return err
	}
	x, _, cursor, err := a.applySimplePosts(before, posts, q.Postings, q.SimpleFlotation, false)
	if err != nil {
		return err
	}
	if cursor != len(q.SimpleFlotation) || len(q.Nodes) != len(x) {
		return fmt.Errorf("V3 simple audit: source quote omitted/added flotation or wet nodes")
	}
	for i, n := range q.Nodes {
		got := simpleStockOf(n)
		if err := validateSimple(a.nodes[i], &got); err != nil {
			return err
		}
		if err := compareSimple(fmt.Sprintf("Simple source quote node %d", i), &got, &x[i]); err != nil {
			return err
		}
	}
	return nil
}
