package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water"
)

// Gross fluxes, not sums of net daily changes. The input here is the same
// full day that passed the independent source audit. These totals are a
// published projection; they cannot fund any operator or alter the ACK.
type v3StockFlow struct {
	Opening  string `json:"opening"`
	Incoming string `json:"in"`
	Outgoing string `json:"out"`
	Closing  string `json:"closing"`
}
type flowTotals struct {
	opening, in, out, closing big.Int
}

func addTerms(z *big.Int, amounts ...int64) {
	var term big.Int
	for _, v := range amounts {
		if v != 0 {
			z.Add(z, term.SetInt64(v))
		}
	}
}
func (f *flowTotals) stock(a, b int64) {
	addTerms(&f.opening, a)
	addTerms(&f.closing, b)
}
func (f *flowTotals) post(x int64) {
	if x >= 0 {
		addTerms(&f.in, x)
		return
	}
	var term big.Int
	f.out.Sub(&f.out, term.SetInt64(x))
}
func (f *flowTotals) publish(name string) (v3StockFlow, error) {
	var check big.Int
	check.Add(&f.opening, &f.in)
	check.Sub(&check, &f.out)
	if check.Cmp(&f.closing) != 0 || f.opening.Sign() < 0 || f.closing.Sign() < 0 || f.in.Sign() < 0 || f.out.Sign() < 0 {
		return v3StockFlow{}, fmt.Errorf("stable daily flow %s: gross postings do not reproduce the closing inventory", name)
	}
	return v3StockFlow{f.opening.String(), f.in.String(), f.out.String(), f.closing.String()}, nil
}

// For liquid water in the mixed layer and floating ice, this counts phase
// and surface flows. Horizontal transport is interior to the global pool.
func stableGrossFlows(before v3.State, day cloudfallout.DayResult, ice []water.IceSupport) (map[string]v3StockFlow, error) {
	t, end := day.Trace.Core, day.State.Core
	n := len(before.Dry)
	if len(end.Dry) != n || len(t.Prepared.DryEvap) != n || len(t.FinalDry.Water) != n || len(t.FinalDry.BareDeposits) != n || len(t.FinalDry.Flora) != n || len(ice) != len(end.Ice) || len(ice) != len(before.Ice) || len(t.Ice) != len(ice) || len(t.Prepared.IceEvap) != len(ice) || len(before.Wet.Nodes) != len(end.Wet.Nodes) {
		return nil, fmt.Errorf("stable daily flow: actual opening/receiver dimensions differ")
	}
	var soil, snow, groundSnow, groundIce, shelfSnow, shelfIce, live, litter, liquid, saline, floating, detached, berg flowTotals
	for i, d := range before.Dry {
		close := end.Dry[i]
		dep, e, w := t.FinalDry.BareDeposits[i], t.Prepared.DryEvap[i], t.FinalDry.Water[i]
		soil.stock(d.Water.SoilLiquidKg, close.Water.SoilLiquidKg)
		addTerms(&soil.in, dep.RainKg, dep.DewLiquidKg, w.Melted.Kg)
		addTerms(&soil.out, e.LiquidEvaporatedKg, w.RunoffKg)
		snow.stock(d.Water.Snow.Kg, close.Water.Snow.Kg)
		addTerms(&snow.in, dep.Snowfall.Kg, dep.Frost.Kg)
		addTerms(&snow.out, e.SnowSublimated.Kg, w.Melted.Kg)
		f := t.FinalDry.Flora[i].Flux
		live.stock(d.Flora.LiveKgC, close.Flora.LiveKgC)
		addTerms(&live.in, f.AssimilationKgC)
		addTerms(&live.out, f.AutotrophicRespirationKgC, f.TurnoverKgC)
		litter.stock(d.Flora.DetritusKgC, close.Flora.DetritusKgC)
		addTerms(&litter.in, f.TurnoverKgC)
		addTerms(&litter.out, f.DetritusRespirationKgC)
	}
	for _, src := range day.Trace.Receivers.MaterialBare {
		for _, r := range src.Actual.Receipts {
			if r.Accepted {
				addTerms(&soil.in, r.LiquidKg)
				addTerms(&snow.in, r.IceKg)
			}
		}
		addTerms(&soil.out, src.Actual.Application.Applied.RunoffKg)
	}
	for i, s := range ice {
		a, b := &groundSnow, &groundIce
		if s.Kind == water.ShelfIceSupport {
			a, b = &shelfSnow, &shelfIce
		}
		f := t.Ice[i].Flux
		a.stock(before.Ice[i].Snow.Kg, end.Ice[i].Snow.Kg)
		addTerms(&a.in, f.Snowfall.Kg, f.Frost.Kg)
		addTerms(&a.out, t.Prepared.IceEvap[i].Sublimated.Kg, f.Melted.Kg, f.SMBAdmission.Kg)
		b.stock(before.Ice[i].SMB.Kg, end.Ice[i].SMB.Kg)
		addTerms(&b.in, f.SMBAdmission.Kg)
		addTerms(&b.out, f.Calved.Kg)
	}
	for _, src := range day.Trace.Receivers.Grounded {
		for _, r := range src.Receipts {
			if r.Accepted {
				addTerms(&groundSnow.in, r.Snow.Kg)
			}
		}
	}
	for _, src := range day.Trace.Receivers.Shelf {
		for _, r := range src.Receipts {
			if r.Accepted {
				addTerms(&shelfSnow.in, r.Snow.Kg)
			}
		}
	}
	for i, w := range before.Wet.Nodes {
		e := end.Wet.Nodes[i]
		liquid.stock(w.Column.LiquidKg, e.Column.LiquidKg)
		saline.stock(w.Column.IceKg, e.Column.IceKg)
		floating.stock(w.FloatingSnowKg, e.FloatingSnowKg)
		detached.stock(w.DetachedSnowKg, e.DetachedSnowKg)
		berg.stock(w.IcebergKg, e.IcebergKg)
	}
	for i := range t.Wet.Postings {
		r := &t.Wet.Postings[i]
		if !r.Accepted {
			continue
		}
		liquid.post(r.LiquidKg)
		saline.post(r.IceKg)
		floating.post(r.FloatingSnowKg)
		berg.post(r.IcebergKg)
	}
	for _, r := range t.Wet.Phases {
		addTerms(&saline.in, r.FrozenKg)
		addTerms(&saline.out, r.MeltedKg)
		addTerms(&liquid.in, r.MeltedKg)
		addTerms(&liquid.out, r.FrozenKg)
	}
	for _, r := range t.Wet.SimpleFlotation {
		addTerms(&floating.out, r.DetachedKg)
		addTerms(&detached.in, r.DetachedKg)
	}
	for _, r := range t.Wet.SimplePhases {
		addTerms(&detached.out, r.SnowMeltKg)
		addTerms(&berg.out, r.IcebergMeltKg)
		addTerms(&liquid.in, r.SnowMeltKg, r.IcebergMeltKg)
	}
	var calved big.Int
	if calved.Add(&groundIce.out, &shelfIce.out).Cmp(&berg.in) != 0 {
		return nil, fmt.Errorf("stable daily flow: calved source not matched by actual iceberg receipts")
	}
	records := make(map[string]v3StockFlow, 13)
	for _, entry := range []struct {
		name string
		flow *flowTotals
	}{
		{"soil", &soil}, {"dry_snow", &snow}, {"ground_snow", &groundSnow}, {"ground_smb", &groundIce}, {"shelf_snow", &shelfSnow}, {"shelf_smb", &shelfIce}, {"liquid", &liquid}, {"modeled_saline_ice", &saline}, {"floating_snow", &floating}, {"detached_snow", &detached}, {"iceberg", &berg}, {"live_kg_c", &live}, {"detritus_kg_c", &litter},
	} {
		row, err := entry.flow.publish(entry.name)
		if err != nil {
			return nil, err
		}
		records[entry.name] = row
	}
	return records, nil
}
