package v3audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func parcelShare(p water.IceSupportParcel, kg int64) *big.Int {
	if kg == 0 {
		return new(big.Int)
	}
	return new(big.Int).Quo(new(big.Int).Mul(joules(p.ColdJ), number(kg)), number(p.Kg))
}
func largest(maximum int64, can func(int64) bool) int64 {
	lo, hi := int64(0), maximum
	for lo < hi {
		mid := lo + (hi-lo)/2 + 1
		if can(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}
func phaseCost(p water.IceSupportParcel, kg, factor int64) *big.Int {
	return difference(multiply(kg, factor), parcelShare(p, kg))
}
func removal(name string, old, out water.IceSupportParcel, spent model.WideJ, factor int64) error {
	if !validSolid(old) || !validSolid(out) || out.Kg > old.Kg {
		return fmt.Errorf("V3 audit %s: invalid source parcel", name)
	}
	if err := same(name+" proportional cold", joules(out.ColdJ), parcelShare(old, out.Kg)); err != nil {
		return err
	}
	return same(name+" paid phase heat", joules(spent), phaseCost(old, out.Kg, factor))
}
func leftParcel(old, out water.IceSupportParcel) (water.IceSupportParcel, error) {
	if old.Kg < 0 || out.Kg < 0 || out.Kg > old.Kg {
		return water.IceSupportParcel{}, auditwhole.ErrShape
	}
	w := difference(joules(old.ColdJ), joules(out.ColdJ))
	remainingColdJ, err := encodeWords(w)
	if err != nil {
		return water.IceSupportParcel{}, fmt.Errorf("V3 audit encode exact joules: %w", err)
	}
	return water.IceSupportParcel{Kg: old.Kg - out.Kg, ColdJ: remainingColdJ}, nil
}

// Used only to construct expected evidence; conversion is independently
// encoded rather than calling the production WideJ codec.
func encodeWords(n *big.Int) (model.WideJ, error) {
	return auditwhole.Encode(n)
}

func (a *Auditor) checkPreparation(g model.Grid, old v3.State, t v3.Trace, sites [][]exposure) (*big.Int, error) {
	n := len(g.Cells)
	evap := make([]big.Int, n)
	landDebit, iceDebit := make([]big.Int, n), make([]big.Int, n)
	quotas := make([]runoff.EvaporationDemand, len(a.terrain))
	for cell, c := range g.Cells {
		parts, err := partition(t.Prepared.Requests[cell].Requested, c.AreaM2, sites[cell])
		if err != nil {
			return nil, fmt.Errorf("V3 audit partition source requests: %w", err)
		}
		for k, s := range sites[cell] {
			req := parts[k].Requested.EvapKg
			var origin runoff.RunoffOrigin
			var remainder int64
			grant := new(big.Int)
			switch s.kind {
			case bareExposure:
				prior := old.Dry[cell].Water
				p := t.Prepared.DryEvap[cell]
				if err := removal("bare sublimation", prior.Snow, p.SnowSublimated, p.SnowEvapHeatJ, vaporization+latentFusion); err != nil {
					return nil, err
				}
				cool := energy(t.Prepared.Surface[cell].Dry.Bounds.LandCooling, c.AreaM2)
				wantSnow := largest(min(req, prior.Snow.Kg), func(kg int64) bool { return phaseCost(prior.Snow, kg, vaporization+latentFusion).Cmp(cool) <= 0 })
				if p.SnowSublimated.Kg != wantSnow {
					return nil, fmt.Errorf("V3 audit: bare sublimation not greatest paid source request")
				}
				left := difference(cool, joules(p.SnowEvapHeatJ))
				if left.Sign() < 0 {
					return nil, fmt.Errorf("V3 audit: snow spent absent ground heat")
				}
				available := min(req-p.SnowSublimated.Kg, prior.SoilLiquidKg)
				q := new(big.Int).Quo(left, number(vaporization))
				if q.IsInt64() {
					available = min(available, q.Int64())
				}
				snowAfterSublimation, err := leftParcel(prior.Snow, p.SnowSublimated)
				if err != nil {
					return nil, fmt.Errorf("V3 audit remove solid parcel: %w", err)
				}
				if p.LiquidEvaporatedKg != available || p.Stock.SoilLiquidKg != prior.SoilLiquidKg-available || p.Stock.Snow != snowAfterSublimation || p.Stock.Carry != prior.Carry {
					return nil, fmt.Errorf("V3 audit: bare evaporation source stock/policy mismatch")
				}
				if err := same("bare liquid cooling", joules(p.LiquidEvapHeatJ), multiply(available, vaporization)); err != nil {
					return nil, err
				}
				spent := sum(joules(p.SnowEvapHeatJ), joules(p.LiquidEvapHeatJ))
				landDebit[cell].Add(&landDebit[cell], spent)
				evap[cell].Add(&evap[cell], sum(number(available), number(p.SnowSublimated.Kg)))
				origin = runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}
				remainder = req - p.SnowSublimated.Kg - available
				grant.Sub(cool, spent)
			case fixedExposure:
				i := s.index
				support := a.ice[i]
				prior := old.Ice[i]
				p := t.Prepared.IceEvap[i]
				if prior.SupportID != support.ID || prior.Day != old.Day || p.Stock.SupportID != support.ID || p.Stock.Day != old.Day || p.Stock.SMB != prior.SMB || p.Stock.SMBRem != prior.SMBRem || p.Stock.OpeningSnowKg != prior.OpeningSnowKg {
					return nil, fmt.Errorf("V3 audit: opening fixed support changed identity/SMB")
				}
				if err := removal("fixed sublimation", prior.Snow, p.Sublimated, p.HeatSpentJ, vaporization+latentFusion); err != nil {
					return nil, err
				}
				var beforeArea int64
				for _, other := range sites[cell] {
					if other.kind == fixedExposure {
						if other.index == i {
							break
						}
						beforeArea += other.area
					}
				}
				all := energy(t.Prepared.Surface[cell].Dry.Heat.Ice, c.AreaM2)
				allocated := difference(new(big.Int).Quo(new(big.Int).Mul(all, number(beforeArea+support.AreaM2)), number(c.IceSurfaceAreaM2())), new(big.Int).Quo(new(big.Int).Mul(all, number(beforeArea)), number(c.IceSurfaceAreaM2())))
				cool := difference(allocated, multiply(support.AreaM2, 917*2050*150))
				if cool.Sign() < 0 {
					cool.SetInt64(0)
				}
				want := largest(min(req, prior.Snow.Kg), func(kg int64) bool { return phaseCost(prior.Snow, kg, vaporization+latentFusion).Cmp(cool) <= 0 })
				fixedSnowAfterSublimation, err := leftParcel(prior.Snow, p.Sublimated)
				if err != nil {
					return nil, fmt.Errorf("V3 audit remove solid parcel: %w", err)
				}
				if p.Sublimated.Kg != want || p.Stock.Snow != fixedSnowAfterSublimation || p.Stock.PersistentSnowKg != max(0, prior.PersistentSnowKg-want) {
					return nil, fmt.Errorf("V3 audit: fixed sublimation source stock/policy mismatch")
				}
				iceDebit[cell].Add(&iceDebit[cell], joules(p.HeatSpentJ))
				evap[cell].Add(&evap[cell], number(want))
				kind := runoff.GroundedIceSurface
				if support.Kind == water.ShelfIceSupport {
					kind = runoff.ShelfTopSurface
				}
				origin = runoff.RunoffOrigin{CellID: cell, Surface: kind, IceSupportID: support.ID}
				remainder = req - want
				grant.Sub(cool, joules(p.HeatSpentJ))
			case wetExposure:
				var paid int64
				for _, w := range t.Prepared.Surface[cell].Wet {
					if w.Node == s.index {
						paid = w.VaporKg
					}
				}
				if paid < 0 || paid > req {
					return nil, fmt.Errorf("V3 audit: wet evaporation exceeds raw site demand")
				}
				evap[cell].Add(&evap[cell], number(paid))
				continue
			}
			parts := a.origins[origin]
			var total, used int64
			for _, p := range parts {
				total += p.area
			}
			if remainder == 0 || total == 0 {
				continue
			}
			for _, p := range parts {
				previousRequestKg, err := share(remainder, used, total)
				if err != nil {
					return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
				}
				cumulativeRequestKg, err := share(remainder, used+p.area, total)
				if err != nil {
					return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
				}
				request := cumulativeRequestKg - previousRequestKg
				upper := new(big.Int).Quo(new(big.Int).Mul(grant, number(used+p.area)), number(total))
				lower := new(big.Int).Quo(new(big.Int).Mul(grant, number(used)), number(total))
				used += p.area
				coolingGrantJ, err := encodeWords(difference(upper, lower))
				if err != nil {
					return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
				}
				quotas[p.index] = runoff.EvaporationDemand{RequestedKg: request, CoolingGrantJ: coolingGrantJ}
			}
		}
	}
	for i, q := range quotas {
		if q != t.Prepared.RunoffDemand[i] {
			return nil, fmt.Errorf("V3 audit: terrain evaporation request/heat crossed source at %d", a.terrain[i].id)
		}
	}
	var expected []runoff.EvaporationReceipt
	for i, p := range a.terrain {
		d := quotas[i]
		stock := old.Runoff[i]
		if d.RequestedKg == 0 {
			continue
		}
		want := int64(0)
		total := joules(stock.SensibleJ)
		cost := func(kg int64) *big.Int {
			if kg == 0 {
				return new(big.Int)
			}
			return difference(multiply(kg, vaporization), new(big.Int).Quo(new(big.Int).Mul(total, number(kg)), number(stock.Kg)))
		}
		if p.mayEvaporate && stock.Kg > 0 {
			want = largest(min(stock.Kg, d.RequestedKg), func(kg int64) bool { return cost(kg).Cmp(joules(d.CoolingGrantJ)) <= 0 })
		}
		parcelJ := new(big.Int)
		if want > 0 {
			parcelJ.Quo(new(big.Int).Mul(total, number(want)), number(stock.Kg))
		}
		coolingSpentJ, err := encodeWords(cost(want))
		if err != nil {
			return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		vaporEnthalpyJ, err := encodeWords(multiply(want, vaporization))
		if err != nil {
			return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		parcelSensibleJ, err := encodeWords(parcelJ)
		if err != nil {
			return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		e := runoff.EvaporationReceipt{NodeID: p.id, RequestedKg: d.RequestedKg, UnmetKg: d.RequestedKg - want, LiquidParcel: runoff.Liquid{Kg: want, SensibleJ: parcelSensibleJ}, VaporEnthalpyJ: vaporEnthalpyJ, CoolingSpentJ: coolingSpentJ}
		expected = append(expected, e)
		cell := p.origin.CellID
		if cell < 0 || cell >= n {
			return nil, fmt.Errorf("terrain parent out of range")
		}
		evap[cell].Add(&evap[cell], number(want))
		if p.origin.Surface == runoff.BareLandSurface {
			landDebit[cell].Add(&landDebit[cell], cost(want))
		} else {
			iceDebit[cell].Add(&iceDebit[cell], cost(want))
		}
	}
	if len(expected) != len(t.RunoffOpeningEvap) {
		return nil, fmt.Errorf("V3 audit: terrain evaporation receipts omitted")
	}
	for i, e := range expected {
		if e != t.RunoffOpeningEvap[i] {
			return nil, fmt.Errorf("V3 audit: actual pond evaporation/enthalpy mismatch")
		}
	}
	all := new(big.Int)
	for i, c := range g.Cells {
		p := t.Prepared.Dry[i]
		surface := t.Prepared.Surface[i].Dry.Heat
		if p.Water != t.Prepared.DryEvap[i].Stock || p.Flora != old.Dry[i].Flora {
			return nil, fmt.Errorf("V3 audit: prepared dry material is not actual source receipt")
		}
		if err := same("prepared vapor paid once", number(p.VaporKg), sum(number(old.Dry[i].VaporKg), &evap[i])); err != nil {
			return nil, err
		}
		if p.Heat.Air != surface.Air {
			return nil, fmt.Errorf("V3 audit: extra air heat between local quote and transport")
		}
		if err := same("actual ground evaporation debit", energy(p.Heat.Land, c.AreaM2), difference(energy(surface.Land, c.AreaM2), &landDebit[i])); err != nil {
			return nil, err
		}
		if err := same("actual fixed evaporation debit", energy(p.Heat.FixedIce, c.AreaM2), difference(energy(surface.Ice, c.AreaM2), &iceDebit[i])); err != nil {
			return nil, err
		}
		all.Add(all, &evap[i])
	}
	return all, nil
}
