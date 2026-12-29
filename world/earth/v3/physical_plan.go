package v3

import (
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func (p *Physical) plan(cut string, g model.Grid, old State, e Prepared, a model.AirTransfer, _ []model.Forcing, _ []model.V2Drivers) (Planned, error) {
	return p.planLocal(cut, g, old, e, a, nil)
}

func (p *Physical) planLocal(cut string, g model.Grid, old State, e Prepared, a model.AirTransfer, cloud *cloudFalloutPlanning) (Planned, error) {
	n := len(old.Dry)
	o := Planned{DryAfterLocal: make([]DryCell, n), DrySettled: make([]water.DrySettledV3, n), BareDeposits: make([]BareDeposition, n), Condensation: make([]CondensationPlan, n),
		IceForcing: make([]water.IceSupportForcingV3, len(old.Ice)), FixedHeat: slices.Clone(e.FixedHeat)}
	if cloud != nil {
		o.IcePrior = make([]water.IceSupportStockV3, len(e.IceEvap))
		for i := range e.IceEvap {
			o.IcePrior[i] = e.IceEvap[i].Stock
		}
	}
	for cell, c := range g.Cells {
		o.DryAfterLocal[cell] = e.Dry[cell]
		o.DryAfterLocal[cell].Heat.Air = a.Air[cell]
		o.DryAfterLocal[cell].VaporKg = a.VaporKg[cell]
		temp, bounds, err := p.thermal.DiagnoseDryV3(c, o.DryAfterLocal[cell].Heat.Model())
		if err != nil {
			return Planned{}, err
		}
		raw := e.Requests[cell].Requested
		raw.EvapKg = 0
		siteRequests, err := p.partition(cell, raw)
		if err != nil {
			return Planned{}, err
		}
		if cloud != nil {
			if err := cloud.applyResidualRequests(siteRequests); err != nil {
				return Planned{}, err
			}
		}
		offers, err := water.QuoteCondensationV3(a.VaporKg[cell], siteRequests)
		if err != nil {
			return Planned{}, err
		}
		confirmation := CondensationPlan{Cell: cell, Offers: offers, ConfirmedLocal: make([]water.WaterV3SiteDemand, len(offers))}
		for i, site := range p.sites[cell] {
			paid := offers[i].Requested
			confirmation.ConfirmedLocal[i].SiteID = site.id
			switch site.kind {
			case bareSource:
				var barePrior *water.DryStateV3
				if cloud != nil {
					staged := cloud.consumeBarePrior(site.id, e.DryEvap[cell].Stock)
					barePrior = &staged
				}
				frost := int64(0)
				liquidDew := paid.DewKg
				if temp.LandMK < 273150 {
					frost = paid.DewKg
					liquidDew = 0
				}
				snowfall := water.IceSupportParcel{Kg: paid.SnowKg}
				deposition := water.IceSupportParcel{Kg: frost}
				cooling, err := wideEnergy(bounds.LandCooling, c.AreaM2)
				if err != nil {
					return Planned{}, err
				}
				// Without staging, read the prepared stock only after the cooling quote.
				if barePrior == nil {
					barePrior = &e.DryEvap[cell].Stock
				}
				conduct, err := water.QuoteSnowConductionV3(site.area, false, temp.LandMK, barePrior.Snow, snowfall, deposition, cooling)
				if err != nil {
					return Planned{}, err
				}
				o.DryAfterLocal[cell].Heat.Land, err = addWhole(o.DryAfterLocal[cell].Heat.Land, conduct.SurfaceCreditJ, c.AreaM2)
				if err != nil {
					return Planned{}, err
				}
				_, remaining, err := p.thermal.DiagnoseDryV3(c, o.DryAfterLocal[cell].Heat.Model())
				if err != nil {
					return Planned{}, err
				}
				meltGrant, err := wideEnergy(remaining.LandMelt, c.AreaM2)
				if err != nil {
					return Planned{}, err
				}
				request, err := sumMass(barePrior.Snow.Kg, paid.SnowKg, frost)
				if err != nil {
					return Planned{}, err
				}
				settled, err := water.SettleDryV3(site.area, *barePrior, paid.RainKg, liquidDew, snowfall, deposition, request, meltGrant, conduct.SnowCreditJ)
				if err != nil {
					return Planned{}, err
				}
				o.BareDeposits[cell] = BareDeposition{RainKg: paid.RainKg, DewLiquidKg: liquidDew, Snowfall: snowfall, Frost: deposition}
				o.DrySettled[cell] = settled
				o.DryAfterLocal[cell].Water = settled.Stock
				o.DryAfterLocal[cell].Heat.Land, err = subtractWhole(o.DryAfterLocal[cell].Heat.Land, settled.MeltHeatJ, c.AreaM2)
				if err != nil {
					return Planned{}, err
				}
				if settled.RunoffKg > 0 {
					o.TerrainInputs = append(o.TerrainInputs, runoff.RunoffInput{From: runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}, Parcel: runoff.Liquid{Kg: settled.RunoffKg}})
				}
				confirmation.ConfirmedLocal[i].Requested = paid
				if err = creditCondensation(&o.DryAfterLocal[cell].Heat.Air, c.AreaM2, paid.RainKg+liquidDew, paid.SnowKg+frost); err != nil {
					return Planned{}, err
				}
			case iceSource:
				index := site.index
				s := p.config.Ice.Supports[index]
				var fixedPrior *water.IceSupportStockV3
				if cloud != nil {
					original := e.IceEvap[index].Stock
					fixedPrior = &o.IcePrior[index]
					if err := cloud.consumeFixedPrior(s.ID, original, fixedPrior); err != nil {
						return Planned{}, err
					}
				}
				bank := o.FixedHeat[index]
				frost := int64(0)
				liquidDew := paid.DewKg
				if bank.TemperatureMK() < 273150 {
					frost = paid.DewKg
					liquidDew = 0
				}
				snowfall := water.IceSupportParcel{Kg: paid.SnowKg}
				deposition := water.IceSupportParcel{Kg: frost}
				temperature := bank.TemperatureMK()
				// The ordinary path reads its heat bank before the prepared stock.
				if fixedPrior == nil {
					fixedPrior = &e.IceEvap[index].Stock
				}
				conduct, err := water.QuoteSnowConductionV3(site.area, true, temperature, fixedPrior.Snow, snowfall, deposition, bank.CoolingJ())
				if err != nil {
					return Planned{}, err
				}
				bank, err = bank.ExchangeSnow(conduct.SnowCreditJ)
				if err != nil {
					return Planned{}, err
				}
				request, err := sumMass(fixedPrior.Snow.Kg, paid.SnowKg, frost)
				if err != nil {
					return Planned{}, err
				}
				input := water.IceSupportForcingV3{Snowfall: snowfall, Frost: deposition, MeltRequestKg: request, MeltHeatJ: bank.MeltJ(), ConductionJ: conduct.SnowCreditJ}
				q, err := water.QuoteIceSupportV3(cut, s, *fixedPrior, input)
				if err != nil {
					return Planned{}, err
				}
				flux := q.LocalFlux()
				bank, err = bank.PayMelt(flux.MeltHeatSpentJ)
				if err != nil {
					return Planned{}, err
				}
				o.FixedHeat[index] = bank
				o.IceForcing[index] = input
				liquid, err := sumMass(paid.RainKg, liquidDew, flux.Melted.Kg)
				if err != nil {
					return Planned{}, err
				}
				if liquid > 0 {
					kind := runoff.GroundedIceSurface
					if s.Kind == water.ShelfIceSupport {
						kind = runoff.ShelfTopSurface
					}
					o.TerrainInputs = append(o.TerrainInputs, runoff.RunoffInput{From: runoff.RunoffOrigin{CellID: cell, Surface: kind, IceSupportID: s.ID}, Parcel: runoff.Liquid{Kg: liquid}})
				}
				confirmation.ConfirmedLocal[i].Requested = paid
				if err = creditCondensation(&o.DryAfterLocal[cell].Heat.Air, c.AreaM2, paid.RainKg+liquidDew, paid.SnowKg+frost); err != nil {
					return Planned{}, err
				}
			case wetSource:
				var posts []wetstep.Posting
				var groups []WetDeposit
				if cloud == nil {
					posts, groups, err = p.wetDeposits(cut, site, paid, e.Surface[cell])
				} else {
					posts, groups, err = p.cloudFalloutWetDeposits(cut, site, paid, e.Surface[cell], cloud.changes)
				}
				if err != nil {
					return Planned{}, err
				}
				o.WetPosts = append(o.WetPosts, posts...)
				confirmation.WetDeposits = append(confirmation.WetDeposits, groups...)
			}
		}
		if c.BareLandAreaM2() == 0 {
			o.DrySettled[cell] = water.DrySettledV3{Stock: e.Dry[cell].Water}
		}
		var fixed model.WideJ
		for _, index := range p.iceByCell[cell] {
			fixed, err = addWide(fixed, o.FixedHeat[index].SensibleJ())
			if err != nil {
				return Planned{}, err
			}
		}
		o.DryAfterLocal[cell].Heat.FixedIce, err = model.EnergyFromWideJ(fixed, c.AreaM2)
		if err != nil {
			return Planned{}, err
		}
		o.Condensation[cell] = confirmation
	}
	var err error
	if cloud != nil {
		o.TerrainInputs, err = cloud.mergeRunoff(o.TerrainInputs)
		if err != nil {
			return Planned{}, err
		}
	}
	o.RunoffIn, err = p.intake.LocalInputs(o.TerrainInputs)
	return o, err
}

func (p *Physical) wetDeposits(cut string, site physicalSite, paid model.WaterV2Demand, surface heat.SurfaceResultV3) ([]wetstep.Posting, []WetDeposit, error) {
	return p.planWetDeposits(cut, site, paid, surface, nil)
}

func (p *Physical) planWetDeposits(cut string, site physicalSite, paid model.WaterV2Demand, surface heat.SurfaceResultV3, cloud *CloudFalloutPlanInput) ([]wetstep.Posting, []WetDeposit, error) {
	var quoted *heat.WetSurfaceReceiptV3
	for i := range surface.Wet {
		if surface.Wet[i].Node == site.index {
			quoted = &surface.Wet[i]
			break
		}
	}
	if quoted == nil {
		return nil, nil, fmt.Errorf("v3: wet deposition has no accepted local thermal quote")
	}
	s := p.wet[site.index]
	stock := quoted.Closing
	if cloud != nil {
		if actual, ok := cloud.WetPrior[site.index]; ok {
			stock = actual
		}
	}
	prefix := fmt.Sprintf("deposition-v3/%s/%d/%d", cut, site.cell, site.id)
	var posts []wetstep.Posting
	var groups []WetDeposit
	add := func(part model.WaterV2Demand, solid int64, ps []wetstep.Posting) error {
		if len(ps) == 0 {
			return nil
		}
		ids := make([]string, len(ps))
		for i := range ps {
			ids[i] = ps[i].ReceiptID
			ps[i].SourceSurfaceID = site.id
		}
		heat, err := condensationHeat(part.RainKg+part.SnowKg+part.DewKg, solid)
		if err != nil {
			return err
		}
		posts = append(posts, ps...)
		groups = append(groups, WetDeposit{SiteID: site.id, ReceiptIDs: ids, Paid: part, AirHeatJ: heat})
		return nil
	}
	if paid.RainKg > 0 {
		post := wetstep.Posting{ReceiptID: prefix + "/rain", Node: site.index, Kind: wetstep.Rain, SurfaceSupportM2: s.AreaM2, LiquidKg: paid.RainKg}
		if err := add(model.WaterV2Demand{RainKg: paid.RainKg}, 0, []wetstep.Posting{post}); err != nil {
			return nil, nil, err
		}
	}
	if s.AreaM2 > math.MaxInt64/900 {
		return nil, nil, fmt.Errorf("v3: wet exposure is out of range")
	}
	covered := min(s.AreaM2*900, stock.Column.IceKg)
	frost, err := shareMass(paid.DewKg, covered, 0, s.AreaM2*900)
	if err != nil {
		return nil, nil, err
	}
	coveredArea := covered / 900
	liquidDew := paid.DewKg - frost
	if liquidDew > 0 {
		post := wetstep.Posting{ReceiptID: prefix + "/dew", Node: site.index, Kind: wetstep.Dew, SurfaceSupportM2: s.AreaM2, LiquidKg: liquidDew}
		if err := add(model.WaterV2Demand{DewKg: liquidDew}, 0, []wetstep.Posting{post}); err != nil {
			return nil, nil, err
		}
	}
	if frost > 0 && coveredArea > 0 {
		h, err := phaseHeat(frost, -model.FusionJPerKg)
		if err != nil {
			return nil, nil, err
		}
		post := wetstep.Posting{ReceiptID: prefix + "/frost", Node: site.index, Kind: wetstep.Frost, SurfaceSupportM2: coveredArea, FloatingSnowKg: frost, CounterpartHIntoNodeJ: h}
		if err := add(model.WaterV2Demand{DewKg: frost}, frost, []wetstep.Posting{post}); err != nil {
			return nil, nil, err
		}
	}
	snow, err := shareMass(paid.SnowKg, covered, 0, s.AreaM2*900)
	if err != nil {
		return nil, nil, err
	}
	if snow > 0 && coveredArea > 0 {
		h, err := phaseHeat(snow, -model.FusionJPerKg)
		if err != nil {
			return nil, nil, err
		}
		post := wetstep.Posting{ReceiptID: prefix + "/snow", Node: site.index, Kind: wetstep.Snow, SurfaceSupportM2: coveredArea, FloatingSnowKg: snow, CounterpartHIntoNodeJ: h}
		if err := add(model.WaterV2Demand{SnowKg: snow}, snow, []wetstep.Posting{post}); err != nil {
			return nil, nil, err
		}
	}
	openSnow := paid.SnowKg - snow
	if openSnow > 0 {
		open := max(int64(0), s.AreaM2-covered/900)
		if covered%900 != 0 {
			open--
		}
		if cloud != nil {
			openSnow, err = limitCloudFalloutOpenSnow(site.index, openSnow, cloud.WetWarmCap)
			if err != nil {
				return nil, nil, err
			}
		}
		quote, err := heat.QuoteOpenSnowMeltV3(prefix+"/open-snow", site.index, s, stock, open, openSnow, model.WideJ{})
		if err != nil {
			return nil, nil, err
		}
		if err := add(model.WaterV2Demand{SnowKg: quote.AcceptedKg}, quote.AcceptedKg, quote.Posts); err != nil {
			return nil, nil, err
		}
	}
	return posts, groups, nil
}

func condensationHeat(total, solid int64) (model.WideJ, error) {
	if min(total, solid) < 0 || solid > total {
		return model.WideJ{}, fmt.Errorf("v3: invalid actual condensation phase")
	}
	a, err := phaseHeat(total, model.VaporizationJPerKg)
	if err != nil {
		return model.WideJ{}, err
	}
	b, err := phaseHeat(solid, model.FusionJPerKg)
	if err != nil {
		return model.WideJ{}, err
	}
	return addWide(a, b)
}
func creditCondensation(air *model.Energy, area, liquid, solid int64) error {
	total, err := sumMass(liquid, solid)
	if err != nil {
		return err
	}
	j, err := condensationHeat(total, solid)
	if err != nil {
		return err
	}
	*air, err = addWhole(*air, j, area)
	return err
}
func sumMass(parts ...int64) (int64, error) {
	var total int64
	for _, kg := range parts {
		if kg < 0 || kg > math.MaxInt64-total {
			return 0, fmt.Errorf("v3: source mass is negative or overflows")
		}
		total += kg
	}
	return total, nil
}
