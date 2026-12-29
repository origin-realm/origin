package v3audit

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
)

func addDemand(a, b model.WaterV2Demand) model.WaterV2Demand {
	return model.WaterV2Demand{RainKg: a.RainKg + b.RainKg, SnowKg: a.SnowKg + b.SnowKg, DewKg: a.DewKg + b.DewKg, EvapKg: a.EvapKg + b.EvapKg}
}
func addSolid(a, b water.IceSupportParcel) (water.IceSupportParcel, error) {
	mass, ok := auditwhole.Add64(a.Kg, b.Kg)
	if !ok || a.Kg < 0 || b.Kg < 0 {
		return water.IceSupportParcel{}, auditwhole.ErrRange
	}
	coldJ, err := encodeWords(sum(joules(a.ColdJ), joules(b.ColdJ)))
	if err != nil {
		return water.IceSupportParcel{}, fmt.Errorf("V3 audit encode exact joules: %w", err)
	}
	return water.IceSupportParcel{Kg: mass, ColdJ: coldJ}, nil
}
func mk(j *big.Int, area, capacity int64) int64 {
	if area == 0 {
		return 0
	}
	den := multiply(area, capacity)
	return new(big.Int).Quo(sum(new(big.Int).Mul(j, number(2000)), den), new(big.Int).Mul(den, number(2))).Int64()
}

func (a *Auditor) checkCondensation(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure) ([]model.WaterV2Demand, error) {
	return a.checkCondensationAtCuts(g, old, next, t, sites, nil)
}

func (a *Auditor) checkCloudCondensation(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure, ctx CloudAuditContext) ([]model.WaterV2Demand, error) {
	return a.checkCondensationAtCuts(g, old, next, t, sites, &ctx)
}

// The optional cloud context supplies explicit post-cloud local priors and
// residual gas requests, never a replacement whole-day opening state.
func (a *Auditor) checkCondensationAtCuts(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure, cloud *CloudAuditContext) ([]model.WaterV2Demand, error) {
	paid := make([]model.WaterV2Demand, len(g.Cells))
	ordinaryPosts := t.Plan.WetPosts
	prefix := len(t.Prepared.LocalPosts)
	quote := t.LocalQuote
	var sharedWarmCap map[int]model.WideJ
	if cloud != nil {
		cloudN := len(cloud.CloudWetPosts)
		if len(ordinaryPosts) < cloudN || !slices.Equal(ordinaryPosts[:cloudN], cloud.CloudWetPosts) {
			return nil, fmt.Errorf("cloud audit: complete plan cloud prefix changed")
		}
		ordinaryPosts = ordinaryPosts[cloudN:]
		localPrefix := prefix
		prefix += cloudN
		if len(t.SubmittedPosts) < prefix || !slices.Equal(t.SubmittedPosts[localPrefix:prefix], cloud.CloudWetPosts) {
			return nil, fmt.Errorf("cloud audit: original typed cloud prefix changed")
		}
		quote = cloud.PostCloudQuote
		sharedWarmCap = cloud.SharedWarmCap
	}
	if len(t.SubmittedPosts) < prefix+len(ordinaryPosts) || !slices.Equal(t.SubmittedPosts[prefix:prefix+len(ordinaryPosts)], ordinaryPosts) {
		return nil, fmt.Errorf("V3 audit: condensation posting order changed")
	}
	for _, p := range t.SubmittedPosts[prefix+len(ordinaryPosts):] {
		if p.Kind != wetstep.Runoff && p.Kind != wetstep.ShelfDrain && p.Kind != wetstep.CalvedIceberg {
			return nil, fmt.Errorf("V3 audit: unclassified boundary posting %q", p.ReceiptID)
		}
	}
	acks := make(map[string]wetstep.PostingReceipt, len(t.Wet.Postings))
	for _, r := range t.Wet.Postings {
		acks[r.ReceiptID] = r
	}
	planned := make(map[string]wetstep.Posting, len(ordinaryPosts))
	for _, p := range ordinaryPosts {
		planned[p.ReceiptID] = p
	}
	seen := make(map[string]bool)
	var requiredWet []wetstep.Posting
	for cell, c := range g.Cells {
		var requests []water.WaterV3SiteDemand
		if cloud == nil {
			req := t.Prepared.Requests[cell].Requested
			req.EvapKg = 0
			var err error
			requests, err = partition(req, c.AreaM2, sites[cell])
			if err != nil {
				return nil, fmt.Errorf("V3 audit partition source requests: %w", err)
			}
		} else {
			requests = cloud.Residual[cell]
			if len(requests) != len(sites[cell]) {
				return nil, fmt.Errorf("cloud audit: residual site scope differs")
			}
			for i, s := range sites[cell] {
				if requests[i].SiteID != s.id {
					return nil, fmt.Errorf("cloud audit: residual request borrowed another source")
				}
			}
		}
		offers, err := offerFromRaw(t.Air.VaporKg[cell], requests)
		if err != nil {
			return nil, err
		}
		cp, final := t.Plan.Condensation[cell], t.FinalDry.Condensation[cell]
		if cp.Cell != cell || final.Cell != cell || !slices.Equal(offers, cp.Offers) || !slices.Equal(offers, final.Offers) || len(cp.ConfirmedLocal) != len(sites[cell]) {
			return nil, fmt.Errorf("V3 audit cell %d: actual vapor/area-prefix offers differ", cell)
		}
		expected := make([]water.WaterV3SiteDemand, len(sites[cell]))
		bySite := make(map[int]int, len(expected))
		var airHeat big.Int
		for i, s := range sites[cell] {
			expected[i].SiteID = s.id
			bySite[s.id] = i
			q := offers[i].Requested
			local := model.WaterV2Demand{}
			switch s.kind {
			case bareExposure:
				dep := t.FinalDry.BareDeposits[cell]
				if dep != t.Plan.BareDeposits[cell] || dep.RainKg != q.RainKg || dep.Snowfall.Kg != q.SnowKg || sum(number(dep.DewLiquidKg), number(dep.Frost.Kg)).Cmp(number(q.DewKg)) != 0 || dep.DewLiquidKg < 0 || !validSolid(dep.Snowfall) || !validSolid(dep.Frost) || dep.Snowfall.ColdJ != (model.WideJ{}) || dep.Frost.ColdJ != (model.WideJ{}) {
					return nil, fmt.Errorf("V3 audit: bare deposition does not match original actual-vapor offer")
				}
				frost := int64(0)
				if mk(energy(t.Prepared.Dry[cell].Heat.Land, c.AreaM2), c.LandNoIceM2, 1_800_000) < 273150 {
					frost = q.DewKg
				}
				if dep.Frost.Kg != frost {
					return nil, fmt.Errorf("V3 audit: warm dew/cold frost misclassified on bare land")
				}
				settled := t.FinalDry.Water[cell]
				if settled != t.Plan.DrySettled[cell] {
					return nil, fmt.Errorf("V3 audit: bare finalization changed paid source process")
				}
				var before water.DryStateV3
				if cloud == nil {
					before = t.Prepared.DryEvap[cell].Stock
				} else {
					var present bool
					before, present = cloud.BarePrior[cell]
					if !present {
						return nil, fmt.Errorf("cloud audit: actual post-cloud bare prior missing")
					}
				}
				incoming, err := addSolid(dep.Snowfall, dep.Frost)
				if err != nil {
					return nil, fmt.Errorf("V3 audit combine solid parcels: %w", err)
				}
				snow, err := addSolid(before.Snow, incoming)
				if err != nil {
					return nil, fmt.Errorf("V3 audit combine solid parcels: %w", err)
				}
				snow.ColdJ, err = encodeWords(sum(joules(snow.ColdJ), joules(settled.ConductionJ)))
				if err != nil {
					return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
				}
				if err := removal("bare snow melt", snow, settled.Melted, settled.MeltHeatJ, latentFusion); err != nil {
					return nil, err
				}
				wantSnow, err := leftParcel(snow, settled.Melted)
				if err != nil {
					return nil, fmt.Errorf("V3 audit remove solid parcel: %w", err)
				}
				liquid := sum(number(before.SoilLiquidKg), number(dep.RainKg), number(dep.DewLiquidKg), number(settled.Melted.Kg))
				overflow := new(big.Int).Sub(liquid, multiply(c.LandNoIceM2, 150))
				if overflow.Sign() < 0 {
					overflow.SetInt64(0)
				}
				if err := same("bare actual runoff", number(settled.RunoffKg), overflow); err != nil {
					return nil, err
				}
				if settled.Stock.Snow != wantSnow || settled.Stock.SoilLiquidKg < 0 || number(settled.Stock.SoilLiquidKg).Cmp(difference(liquid, overflow)) != 0 || settled.Stock.Carry != before.Carry {
					return nil, fmt.Errorf("V3 audit: bare snow/soil individual endpoint mismatch")
				}
				want := settled.Stock
				want.Carry = t.Prepared.Requests[cell].Carry
				if next.Dry[cell].Water != want {
					return nil, fmt.Errorf("V3 audit: final bare stock/forcing fraction mismatch")
				}
				if err := same("bare active layer phase/conduction debit", energy(next.Dry[cell].Heat.Land, c.AreaM2), sum(energy(t.Prepared.Dry[cell].Heat.Land, c.AreaM2), negative(joules(settled.ConductionJ)), negative(joules(settled.MeltHeatJ)))); err != nil {
					return nil, err
				}
				local = q
				airHeat.Add(&airHeat, difference(multiply(q.RainKg+q.SnowKg+q.DewKg, vaporization), parcelH(incoming)))
			case fixedExposure:
				input := t.Plan.IceForcing[s.index]
				if input.Snowfall.Kg != q.SnowKg || input.Snowfall.ColdJ != (model.WideJ{}) || input.Frost.ColdJ != (model.WideJ{}) || input.Frost.Kg < 0 || input.Frost.Kg > q.DewKg || input.SublimationRequestKg != 0 || input.SublimationHeatJ != (model.WideJ{}) {
					return nil, fmt.Errorf("V3 audit: fixed deposition not tied to actual site vapor")
				}
				bank := t.Prepared.FixedHeat[s.index].SensibleJ()
				frost := int64(0)
				if mk(joules(bank), s.area, 917*2050) < 273150 {
					frost = q.DewKg
				}
				if input.Frost.Kg != frost {
					return nil, fmt.Errorf("V3 audit: fixed dew/frost assigned another surface temperature")
				}
				local = q
				airHeat.Add(&airHeat, difference(multiply(q.RainKg+q.SnowKg+q.DewKg, vaporization), sum(parcelH(input.Snowfall), parcelH(input.Frost))))
			case wetExposure:
				ps, err := a.requiredWetDeposits(t.OpeningCut, cell, s, q, quote.Nodes[s.index], sharedWarmCap)
				if err != nil {
					return nil, err
				}
				requiredWet = append(requiredWet, ps...)
			}
			if cp.ConfirmedLocal[i] != (water.WaterV3SiteDemand{SiteID: s.id, Requested: local}) {
				return nil, fmt.Errorf("V3 audit: local source confirmation differs from applied deposit")
			}
			expected[i].Requested = local
		}
		for _, group := range cp.WetDeposits {
			index, ok := bySite[group.SiteID]
			if !ok || sites[cell][index].kind != wetExposure || len(group.ReceiptIDs) == 0 {
				return nil, fmt.Errorf("V3 audit: wet group borrowed another source")
			}
			site := sites[cell][index]
			var demand model.WaterV2Demand
			var h big.Int
			accepted := 0
			for _, id := range group.ReceiptIDs {
				p, ok := planned[id]
				ack, got := acks[id]
				if !ok || !got || seen[id] || p.Node != site.index || p.SourceSurfaceID != site.id {
					return nil, fmt.Errorf("V3 audit: missing/duplicate/wrong-site full wet deposit")
				}
				seen[id] = true
				switch p.Kind {
				case wetstep.Rain:
					demand.RainKg += p.LiquidKg
				case wetstep.Dew:
					demand.DewKg += p.LiquidKg
				case wetstep.Snow:
					demand.SnowKg += p.FloatingSnowKg
				case wetstep.Frost:
					demand.DewKg += p.FloatingSnowKg
				case wetstep.OpenSnowMelt:
					demand.SnowKg += p.LiquidKg
				case wetstep.HeatOnly:
				default:
					return nil, fmt.Errorf("V3 audit: wet deposit changed physical phase")
				}
				h.Add(&h, joules(p.CounterpartHIntoNodeJ))
				if ack.Accepted {
					accepted++
				}
			}
			if demand != group.Paid || demand.RainKg+demand.SnowKg+demand.DewKg <= 0 {
				return nil, fmt.Errorf("V3 audit: group paid assertion differs from actual typed masses")
			}
			counterpart := difference(multiply(demand.RainKg+demand.SnowKg+demand.DewKg, vaporization), &h)
			if err := same("wet atmosphere actual enthalpy counterpart", joules(group.AirHeatJ), counterpart); err != nil {
				return nil, err
			}
			if accepted != 0 && accepted != len(group.ReceiptIDs) {
				return nil, fmt.Errorf("V3 audit: partially accepted wet mass/heat pair")
			}
			if accepted > 0 {
				expected[index].Requested = addDemand(expected[index].Requested, demand)
				airHeat.Add(&airHeat, counterpart)
			}
		}
		for i, q := range expected {
			for k, v := range demandWords(q.Requested) {
				if v < 0 || v > demandWords(offers[i].Requested)[k] {
					return nil, fmt.Errorf("V3 audit: deposit exceeds original offer")
				}
			}
			paid[cell] = addDemand(paid[cell], q.Requested)
		}
		remaining := new(big.Int).Sub(number(t.Air.VaporKg[cell]), sum(number(paid[cell].RainKg), number(paid[cell].SnowKg), number(paid[cell].DewKg)))
		if !slices.Equal(final.Confirmed, expected) || final.Paid != paid[cell] || remaining.Sign() < 0 || remaining.Cmp(number(final.RemainingVaporKg)) != 0 || remaining.Cmp(number(next.Dry[cell].VaporKg)) != 0 {
			return nil, fmt.Errorf("V3 audit: paid source confirmation/actual vapor endpoint differs")
		}
		if err := same("post-condensation actual air heat", energy(next.Dry[cell].Heat.Air, c.AreaM2), sum(energy(t.Air.Air[cell], c.AreaM2), &airHeat)); err != nil {
			return nil, err
		}
		var fixedDebit big.Int
		for i, support := range a.ice {
			if support.Cell == cell {
				fixedDebit.Add(&fixedDebit, sum(joules(t.Ice[i].Flux.ConductionJ), joules(t.Ice[i].Flux.MeltHeatSpentJ)))
			}
		}
		if err := same("post-condensation fixed phase/conduction debit", energy(next.Dry[cell].Heat.FixedIce, c.AreaM2), difference(energy(t.Prepared.Dry[cell].Heat.FixedIce, c.AreaM2), &fixedDebit)); err != nil {
			return nil, err
		}
		if c.LandNoIceM2 == 0 {
			if t.FinalDry.BareDeposits[cell] != (v3.BareDeposition{}) || next.Dry[cell].Water.SoilLiquidKg != 0 || next.Dry[cell].Water.Snow != (water.IceSupportParcel{}) || next.Dry[cell].Heat.Land != (model.Energy{}) {
				return nil, fmt.Errorf("V3 audit: absent bare surface received water/heat")
			}
		}
		actual := next.Dry[cell]
		actual.Water.Carry = old.Dry[cell].Water.Carry
		if t.FinalDry.Cells[cell] != actual || t.FinalDry.Temperature[cell] != t.FinalTemperature[cell] {
			return nil, fmt.Errorf("V3 audit: final trace/committed cell or common-frame diagnostic differs")
		}
	}
	if len(seen) != len(planned) {
		return nil, fmt.Errorf("V3 audit: wet posting lacks an explicit source confirmation")
	}
	if !slices.Equal(requiredWet, ordinaryPosts) {
		if a.wholeIceContact {
			return nil, a.wetDepositFirstDifferenceError(old.Day+1, g, t, requiredWet, ordinaryPosts)
		}
		return nil, fmt.Errorf("V3 audit: wet deposits/affordable open-snow melt differ from actual exposed source law")
	}
	return paid, nil
}

func (a *Auditor) requiredWetDeposits(cut string, cell int, s exposure, q model.WaterV2Demand, stock wetstep.NodeStock, sharedWarmCap map[int]model.WideJ) ([]wetstep.Posting, error) {
	area := a.wet.nodes[s.index].AreaM2
	den := multiply(area, 900)
	if !den.IsInt64() {
		return nil, fmt.Errorf("V3 audit: unrepresentable wet exposure")
	}
	covered := min(den.Int64(), stock.Column.IceKg)
	// Only the archival legacy rule rounded up an unrepresentable fraction.
	// The whole-area audit expects unconfirmed solid demand to stay vapor.
	areaForSolid := covered / 900
	if !a.wholeIceContact {
		areaForSolid = max(1, areaForSolid)
	}
	base := fmt.Sprintf("deposition-v3/%s/%d/%d", cut, cell, s.id)
	var posts []wetstep.Posting
	add := func(p wetstep.Posting) { p.SourceSurfaceID = s.id; p.Node = s.index; posts = append(posts, p) }
	if q.RainKg > 0 {
		add(wetstep.Posting{ReceiptID: base + "/rain", Kind: wetstep.Rain, SurfaceSupportM2: area, LiquidKg: q.RainKg})
	}
	frost, err := share(q.DewKg, covered, den.Int64())
	if err != nil {
		return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
	}
	dew := q.DewKg - frost
	if dew > 0 {
		add(wetstep.Posting{ReceiptID: base + "/dew", Kind: wetstep.Dew, SurfaceSupportM2: area, LiquidKg: dew})
	}
	if frost > 0 && areaForSolid > 0 {
		frostEnthalpyJ, err := encodeWords(multiply(frost, -latentFusion))
		if err != nil {
			return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		add(wetstep.Posting{ReceiptID: base + "/frost", Kind: wetstep.Frost, SurfaceSupportM2: areaForSolid, FloatingSnowKg: frost, CounterpartHIntoNodeJ: frostEnthalpyJ})
	}
	snow, err := share(q.SnowKg, covered, den.Int64())
	if err != nil {
		return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
	}
	if snow > 0 && areaForSolid > 0 {
		snowEnthalpyJ, err := encodeWords(multiply(snow, -latentFusion))
		if err != nil {
			return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		add(wetstep.Posting{ReceiptID: base + "/snow", Kind: wetstep.Snow, SurfaceSupportM2: areaForSolid, FloatingSnowKg: snow, CounterpartHIntoNodeJ: snowEnthalpyJ})
	}
	openArea := (den.Int64() - covered) / 900
	requested := q.SnowKg - snow
	if openArea > 0 && requested > 0 && stock.Column.LiquidKg > 0 {
		grant := difference(joules(stock.Column.LiquidSensibleJ), liquidAt(stock.Column.LiquidKg, interfaceMK))
		if grant.Sign() > 0 {
			grant.Mul(grant, number(openArea)).Quo(grant, number(area))
			funded := new(big.Int).Quo(grant, number(latentFusion))
			paid := min(requested, int64(^uint64(0)>>1)-stock.Column.LiquidKg)
			if cap, exists := sharedWarmCap[s.index]; exists {
				j := joules(cap)
				if j.Sign() < 0 {
					return nil, fmt.Errorf("cloud audit: negative private shared snow cap")
				}
				maxPaid := new(big.Int).Quo(j, number(latentFusion))
				if maxPaid.IsInt64() {
					paid = min(paid, maxPaid.Int64())
				}
			}
			if funded.IsInt64() {
				paid = min(paid, funded.Int64())
			}
			if paid > 0 {
				cost := multiply(paid, latentFusion)
				negativeCost, err := encodeWords(negative(cost))
				if err != nil {
					return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
				}
				add(wetstep.Posting{ReceiptID: base + "/open-snow:heat", Kind: wetstep.HeatOnly, LiquidSensibleJ: negativeCost, CounterpartHIntoNodeJ: negativeCost})
				meltCostJ, err := encodeWords(cost)
				if err != nil {
					return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
				}
				add(wetstep.Posting{ReceiptID: base + "/open-snow:liquid", Kind: wetstep.OpenSnowMelt, SurfaceSupportM2: openArea, LiquidKg: paid, MeltHeatIntoNodeJ: meltCostJ})
			}
		}
	}
	return posts, nil
}
