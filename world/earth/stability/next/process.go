package nextgate

import (
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

type IcePiece struct {
	NodeID                         string
	Cell                           int
	IceKg                          int64
	AreaNumerator, AreaDenominator string
	Available                      bool
}
type ProcessDay struct {
	// Rain, snow, positive E. Credits from truly accepted old-cloud fallout
	// may be in ClimatePaid; ExtraCloudRain/Snow remain separate, not counted
	// again as climate fulfillment. CheckActual binds sites and phase credits.
	ClimateRequested, ClimatePaid                                       [3][]int64
	ExtraCloudRain, ExtraCloudSnow                                      []int64
	CloudRainCredit, CloudSnowCredit                                    []int64
	Assimilation, AutotrophicRespiration, DetritusRespiration, Turnover []int64
	Occurred                                                            map[string]bool
	IcePieces                                                           []IcePiece
	TropicalCoveredM2                                                   []*big.Rat
	TropicalCoverKnown                                                  []bool
}

var requiredProcesses = []string{"rain", "snow", "evaporation", "runoff", "fixed-snow-to-sea", "sea-ice-growth", "sea-ice-melt", "carbon-assimilation", "carbon-turnover", "carbon-respiration", "air-heat-transport", "vapor-transport", "sea-heat-transport"}

func fromInt(v int64) model.WideJ {
	if v < 0 {
		return model.WideJ{High: -1, Low: uint64(v)}
	}
	return model.WideJ{Low: uint64(v)}
}
func (c *count192) addInt(v int64) { w := fromInt(v); c.add(w.High, w.Low) }

func (o *Observer) observeProcesses(day Day, month int) {
	p := day.Process
	n := len(o.plan.Grid.Cells)
	if p == nil {
		o.missing("process.trace", "actual source/demand/phase/process evidence unavailable")
		return
	}
	for component := 0; component < 3; component++ {
		if len(p.ClimateRequested[component]) != n || len(p.ClimatePaid[component]) != n {
			o.missing("process.requests", "complete separate climate rain/snow/E request and actual payments missing")
			return
		}
	}
	for component := 0; component < 3; component++ {
		for cell := 0; cell < n; cell++ {
			req, paid := p.ClimateRequested[component][cell], p.ClimatePaid[component][cell]
			o.hardCheck(Check{Name: "daily.nonnegative-demand-and-payment", Passed: req >= 0 && paid >= 0 && paid <= req, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
			o.current.requests[2*component][cell].addInt(req)
			o.current.requests[2*component+1][cell].addInt(paid)
			o.current.monthlyRequests[2*component][month*n+cell].addInt(req)
			o.current.monthlyRequests[2*component+1][month*n+cell].addInt(paid)
			if component < 2 {
				o.current.precip[0][month*n+cell].addInt(req)
				o.current.precip[1][month*n+cell].addInt(paid)
			}
		}
	}
	for cell := 0; cell < n; cell++ {
		o.current.requestDays[month*n+cell]++
	}
	for _, name := range requiredProcesses {
		o.current.occurred[name] = o.current.occurred[name] || p.Occurred[name]
	}
	if len(p.ExtraCloudRain) != n || len(p.ExtraCloudSnow) != n || len(p.CloudRainCredit) != n || len(p.CloudSnowCredit) != n {
		o.missing("process.cloud-fallout-split", "actual climate credits and extra cloud liquid/ice receipts missing, not zero")
	} else {
		for cell := 0; cell < n; cell++ {
			credits := [2]int64{p.CloudRainCredit[cell], p.CloudSnowCredit[cell]}
			extra := [2]int64{p.ExtraCloudRain[cell], p.ExtraCloudSnow[cell]}
			for phase := 0; phase < 2; phase++ {
				o.hardCheck(Check{Name: "daily.cloud-credit-and-extra-domain", Passed: credits[phase] >= 0 && credits[phase] <= p.ClimatePaid[phase][cell] && extra[phase] >= 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
				o.current.cloudCredit[phase][month*n+cell].addInt(credits[phase])
				o.current.extraCloud[phase][month*n+cell].addInt(extra[phase])
			}
			o.current.cloudSplitDays[month*n+cell]++
		}
	}
	if len(p.Assimilation) != n || len(p.AutotrophicRespiration) != n || len(p.DetritusRespiration) != n || len(p.Turnover) != n {
		o.missing("process.carbon", "actual independent live/detritus source receipts missing")
	} else {
		var assimilation, autoResp, detResp big.Int
		for cell := 0; cell < n; cell++ {
			o.hardCheck(Check{Name: "daily.carbon.nonnegative-processes", Passed: p.Assimilation[cell] >= 0 && p.AutotrophicRespiration[cell] >= 0 && p.DetritusRespiration[cell] >= 0 && p.Turnover[cell] >= 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
			assimilation.Add(&assimilation, big.NewInt(p.Assimilation[cell]))
			autoResp.Add(&autoResp, big.NewInt(p.AutotrophicRespiration[cell]))
			detResp.Add(&detResp, big.NewInt(p.DetritusRespiration[cell]))
			o.current.assimilation[cell].addInt(p.Assimilation[cell])
			live0, liveOK := o.roleRaw(day.Before, "live-carbon", cell)
			live1, liveNext := o.roleRaw(day.After, "live-carbon", cell)
			dead0, deadOK := o.roleRaw(day.Before, "detritus-carbon", cell)
			dead1, deadNext := o.roleRaw(day.After, "detritus-carbon", cell)
			if liveOK && liveNext && deadOK && deadNext {
				liveWant := new(big.Int).Sub(new(big.Int).Sub(new(big.Int).Add(live0, big.NewInt(p.Assimilation[cell])), big.NewInt(p.AutotrophicRespiration[cell])), big.NewInt(p.Turnover[cell]))
				deadWant := new(big.Int).Sub(new(big.Int).Add(dead0, big.NewInt(p.Turnover[cell])), big.NewInt(p.DetritusRespiration[cell]))
				o.hardCheck(Check{Name: "daily.carbon.live-pool", Passed: live1.Cmp(liveWant) == 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
				o.hardCheck(Check{Name: "daily.carbon.detritus-pool", Passed: dead1.Cmp(deadWant) == 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
			}
		}
		o.hardCheck(Check{Name: "daily.carbon.actual-gross-source-binding", Passed: assimilation.Cmp(rawInteger(day.AssimilationKgC)) == 0 && autoResp.Cmp(rawInteger(day.AutotrophicRespirationKgC)) == 0 && detResp.Cmp(rawInteger(day.DetritusRespirationKgC)) == 0, Day: day.Receipt.Day})
	}
	o.inspectIce(day, p)
}

func (o *Observer) inspectIce(day Day, p *ProcessDay) {
	n := len(o.plan.Grid.Cells)
	rho := math.Float64frombits(o.plan.PureIceDensityBits)
	if !positive(rho) || o.plan.Capabilities["pure-salt-ice-mass-and-actual-area"] == "" {
		o.missing("ice.actual-geometry", "pure ice mass/real ice-piece area/density binding unavailable")
		return
	}
	mass := make([]big.Int, n)
	seen := map[string]bool{}
	for _, piece := range p.IcePieces {
		support, exists := o.plan.WetNodes[piece.NodeID]
		if !piece.Available {
			o.missing("ice.actual-geometry", "at least one real ice-piece measurement unavailable")
			continue
		}
		area, ok := new(big.Rat).SetString(piece.AreaNumerator + "/" + piece.AreaDenominator)
		valid := exists && !seen[piece.NodeID] && piece.Cell == support.Cell && piece.Cell >= 0 && piece.Cell < n && piece.IceKg >= 0 && ok && area.Sign() >= 0
		if valid {
			valid = area.Cmp(new(big.Rat).SetInt64(support.AreaM2)) <= 0 && (piece.IceKg == 0 && area.Sign() == 0 || piece.IceKg > 0 && area.Sign() > 0)
		}
		o.hardCheck(Check{Name: "daily.pure-ice.geometry", Passed: valid, Day: day.Receipt.Day})
		if !valid {
			continue
		}
		seen[piece.NodeID] = true
		mass[piece.Cell].Add(&mass[piece.Cell], big.NewInt(piece.IceKg))
		if piece.IceKg > 0 {
			thickness := new(big.Rat).Quo(new(big.Rat).SetInt64(piece.IceKg), new(big.Rat).Mul(area, new(big.Rat).SetFloat64(rho)))
			shown, _ := thickness.Float64()
			o.hardCheck(Check{Name: "daily.pure-ice.actual-thickness", Unit: "m", Scope: "actual-ice-piece", Value: shown, Limit: 20, Passed: thickness.Cmp(big.NewRat(20, 1)) <= 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[piece.Cell].Row, Col: o.plan.Grid.Cells[piece.Cell].Col, Detail: "exact=" + thickness.RatString()})
		}
	}
	for cell := 0; cell < n; cell++ {
		stock, known := o.roleRaw(day.After, "pure-salt-ice", cell)
		if !known {
			o.missing("ice.pure-stock", "pure salt ice decoder unavailable")
			continue
		}
		o.hardCheck(Check{Name: "daily.pure-ice.piece-stock-binding", Passed: stock.Cmp(&mass[cell]) == 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
	}
	if len(o.plan.OpenSeaAreaM2) != n || len(p.TropicalCoveredM2) != n || len(p.TropicalCoverKnown) != n {
		o.missing("ice.tropical-cover", "actual cover/open-sea domain missing, not zero")
		return
	}
	covered := new(big.Rat)
	var area int64
	for cell, g := range o.plan.Grid.Cells {
		if abs(g.LatitudeMilliDeg) > 20000 || o.plan.OpenSeaAreaM2[cell] == 0 {
			continue
		}
		if !p.TropicalCoverKnown[cell] || p.TropicalCoveredM2[cell] == nil {
			o.missing("ice.tropical-cover", "applicable tropical cell cover missing")
			return
		}
		x := p.TropicalCoveredM2[cell]
		valid := x.Sign() >= 0 && x.Cmp(new(big.Rat).SetInt64(o.plan.OpenSeaAreaM2[cell])) <= 0
		o.hardCheck(Check{Name: "daily.tropical-cover.domain", Passed: valid, Day: day.Receipt.Day})
		covered.Add(covered, x)
		area += o.plan.OpenSeaAreaM2[cell]
	}
	if area == 0 {
		o.missing("domain.tropical-open-sea", "required tropical sea domain empty")
		return
	}
	fraction := covered.Quo(covered, new(big.Rat).SetInt64(area))
	shown, _ := fraction.Float64()
	o.hardCheck(Check{Name: "daily.tropical-sea.not-entirely-frozen", Unit: "area fraction", Scope: "all-days", Value: shown, Limit: 1, Passed: fraction.Cmp(big.NewRat(1, 1)) < 0, Day: day.Receipt.Day, Detail: "exact=" + fraction.RatString()})
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
