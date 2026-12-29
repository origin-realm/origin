package stability

import (
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

func (o *Observer) observeProcesses(day Day, month int) {
	year, doy, _, _ := dateOf(day.Receipt.Day)
	var tropicalArea int64
	tropicalCovered := new(big.Rat)
	for index, cell := range o.layout.Cells {
		trace := day.Trace[index]
		if cover, ok := iceCover(day, index, cell.OceanAreaM2()-cell.NonLandIceM2); ok {
			shown, _ := cover.Float64()
			o.current.iceCoverMonthMean[month*len(o.layout.Cells)+index] += shown * 1e6 / float64(monthLengths[month])
		}
		request, paid, flux := trace.Settled.Requested, trace.Settled.Paid, trace.Settled.Day.Flux
		for component, v := range []int64{request.RainKg, paid.RainKg, request.SnowKg, paid.SnowKg, request.EvapKg, paid.EvapKg} {
			o.current.requests[component][index].add(v)
		}
		o.current.precipRequests[0][month*len(o.layout.Cells)+index].add(request.RainKg)
		o.current.precipRequests[0][month*len(o.layout.Cells)+index].add(request.SnowKg)
		o.current.precipRequests[1][month*len(o.layout.Cells)+index].add(paid.RainKg)
		o.current.precipRequests[1][month*len(o.layout.Cells)+index].add(paid.SnowKg)
		o.current.assimilationRaw[index].add(trace.Flora.Flux.AssimilationKgC)
		o.current.rainRequest[index] += float64(request.RainKg)
		o.current.rainPaid[index] += float64(paid.RainKg)
		o.current.snowRequest[index] += float64(request.SnowKg)
		o.current.snowPaid[index] += float64(paid.SnowKg)
		o.current.evapRequest[index] += float64(request.EvapKg)
		o.current.evapPaid[index] += float64(paid.EvapKg)
		o.current.precipMonthRequest[month*len(o.layout.Cells)+index] += float64(request.RainKg) + float64(request.SnowKg)
		o.current.precipMonthPaid[month*len(o.layout.Cells)+index] += float64(paid.RainKg) + float64(paid.SnowKg)
		o.current.assimilation[index] += float64(trace.Flora.Flux.AssimilationKgC)
		for name, happened := range map[string]bool{
			"rain": paid.RainKg > 0, "snow": paid.SnowKg > 0, "evaporation": paid.EvapKg > 0,
			"runoff": flux.RunoffKg > 0, "fixed-snow-to-sea": trace.Settled.LandCalvingKg > 0 || trace.Settled.FixedNonLandCalvingKg > 0,
			"sea-ice-growth": flux.SeaFreezeKg > 0, "sea-ice-melt": flux.SeaMeltKg > 0,
			"carbon-assimilation": trace.Flora.Flux.AssimilationKgC > 0, "carbon-turnover": trace.Flora.Flux.TurnoverKgC > 0,
			"carbon-respiration": trace.Flora.Flux.RespirationKgC > 0,
		} {
			o.current.process[name] = o.current.process[name] || happened
		}
		latitude := float64(cell.LatitudeMilliDeg) / 1000
		if math.Abs(latitude) >= 30 && math.Abs(latitude) <= 60 {
			hemisphere := 0
			if latitude < 0 {
				hemisphere = 1
			}
			warm := month >= 3 && month <= 8
			if hemisphere == 1 {
				warm = !warm
			}
			weighted := float64(trace.Temperature.AirMK) / 1000 * float64(cell.AreaM2)
			if warm {
				o.current.warmRaw[hemisphere].addProduct(int64(trace.Temperature.AirMK), cell.AreaM2)
				o.current.warmAreaDays[hemisphere] += cell.AreaM2
				o.current.warmSum[hemisphere] += weighted
				o.current.warmWeight[hemisphere] += float64(cell.AreaM2)
			} else {
				o.current.coldRaw[hemisphere].addProduct(int64(trace.Temperature.AirMK), cell.AreaM2)
				o.current.coldAreaDays[hemisphere] += cell.AreaM2
				o.current.coldSum[hemisphere] += weighted
				o.current.coldWeight[hemisphere] += float64(cell.AreaM2)
			}
		}
		if math.Abs(latitude) <= 20 {
			open := cell.OceanAreaM2() - cell.NonLandIceM2
			if open > 0 {
				if cover, ok := iceCover(day, index, open); ok {
					tropicalArea += open
					tropicalCovered.Add(tropicalCovered, new(big.Rat).Mul(cover, new(big.Rat).SetInt64(open)))
				}
			}
		}
	}
	if tropicalArea > 0 {
		fraction := new(big.Rat).Quo(tropicalCovered, new(big.Rat).SetInt64(tropicalArea))
		shown, _ := fraction.Float64()
		put(o.hard, Check{Name: "daily.tropical-sea.not-entirely-frozen", Unit: "area fraction", Scope: "all-days", Value: shown, Limit: 1, Relation: "strictly-less", Passed: fraction.Cmp(big.NewRat(1, 1)) < 0, Year: year, Day: doy, Detail: "exact=" + fraction.RatString()})
	}

	for _, face := range day.AirFaces {
		o.current.process["air-heat-transport"] = o.current.process["air-heat-transport"] || face.DryAirJ != (model.WideJ{})
		o.current.process["vapor-transport"] = o.current.process["vapor-transport"] || face.VaporKg != 0
	}
	for _, face := range day.SeaFaces {
		o.current.process["sea-heat-transport"] = o.current.process["sea-heat-transport"] || face.J != (model.WideJ{})
	}
}

func (o *Observer) checkPhysics() {
	p := o.config.Physics
	if p == (Physics{}) {
		o.unavailable["pinned LGM gas/orbital profile"] = true
	} else {
		valid := p.CO2MilliPPM == 190000 && p.CH4PPB == 375 && p.N2OPPB == 200 && p.EccentricityMillionths == 18994 && p.ObliquityMilliDeg == 22949 && p.PerihelionMinus180MilliDeg == 114420 && p.EquinoxDayOfYear == 80
		value := 0.0
		if !valid {
			value = 1
		}
		put(o.hard, Check{Name: "physics.pmip4-lgm-pin", Unit: "violations", Scope: "profile", Value: value, Relation: "equal", Passed: valid})
	}
	if !validHex(p.CO2ResponseEvidenceSHA256, 64) || o.config.VerifyCO2Evidence == nil || o.config.ProgramRevision == "" || o.config.WorldHash == "" {
		o.unavailable["independently recorded physiological CO2 response evidence"] = true
	} else if err := o.config.VerifyCO2Evidence(EvidenceBinding{SHA256: p.CO2ResponseEvidenceSHA256, ProgramRevision: o.config.ProgramRevision, SourceSHA256: o.config.SourceSHA256, WorldHash: o.config.WorldHash, Physics: p}); err != nil {
		o.unavailable["independently recorded physiological CO2 response evidence"] = true
		put(o.hard, Check{Name: "physics.co2-evidence-binding", Unit: "violations", Scope: "profile", Value: 1, Relation: "equal", Passed: false, Detail: err.Error()})
	}
	if o.config.SeaIceDensityKgM3 <= 0 || math.IsNaN(o.config.SeaIceDensityKgM3) || math.IsInf(o.config.SeaIceDensityKgM3, 0) {
		o.unavailable["pinned dynamic sea-ice density for the 20 m limit"] = true
	}
}

func iceCover(day Day, index int, open int64) (*big.Rat, bool) {
	if len(day.DynamicIce) != 0 {
		area, ok := iceArea(day.DynamicIce[index])
		if !ok {
			return nil, false
		}
		if open <= 0 {
			return new(big.Rat), area.Sign() == 0
		}
		return area.Quo(area, new(big.Rat).SetInt64(open)), true
	}
	if len(day.SeaIceCoverPPM) != 0 {
		return big.NewRat(int64(day.SeaIceCoverPPM[index]), 1_000_000), true
	}
	return nil, false
}
