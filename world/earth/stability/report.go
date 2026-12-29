package stability

import (
	"math/big"
	"sort"
)

// Report evaluates the locked windows without choosing a favorable phase or
// dropping a failed cell. It is not climate validation or product acceptance.
func (o *Observer) Report() Report {
	result := Report{Schema: "origin.earth.stability/1", Status: "incomplete", RunID: o.config.RunID, SourceSHA256: o.config.SourceSHA256,
		WorldHash: o.config.WorldHash, ProgramRevision: o.config.ProgramRevision, StateFamily: "physical-19words", Physics: o.config.Physics, SeaIceDensityKgM3: o.config.SeaIceDensityKgM3,
		CommittedDays: o.lastDay, CompleteYears: o.lastDay / 365, FirstCheckDay: 7665, FinalAnchor: o.lastAnchor, EvidenceSHA256: o.proofDigest,
		Checks: sortedChecks(o.hard), Note: "Fixed-forcing periodic-stability diagnostics only; this does not validate climate against independent observations or authorize acceptance. Reconstruct after a restart by replaying the same committed native days from day 0."}
	if o.v2 {
		result.StateFamily = "earth-v2/1-41words"
	}
	for unavailable := range o.unavailable {
		result.Unavailable = append(result.Unavailable, unavailable)
	}
	sort.Strings(result.Unavailable)
	for _, pair := range o.pairs {
		result.PairYears = append(result.PairYears, pair.year)
		for _, check := range sortedChecks(pair.checks) {
			if !lastPairOnly(check.Name) || pair.year == o.pairs[len(o.pairs)-1].year {
				result.Checks = append(result.Checks, check)
			}
		}
	}
	for _, year := range o.years {
		result.TrendYears = append(result.TrendYears, year.year)
	}
	if len(o.years) >= 10 {
		result.Checks = append(result.Checks, o.trendChecksExact()...)
	}
	first := max(0, len(o.years)-5)
	for _, year := range o.years[first:] {
		result.Checks = append(result.Checks, o.annualChecksExact(year)...)
	}
	sort.SliceStable(result.Checks, func(i, j int) bool {
		a, b := result.Checks[i], result.Checks[j]
		if a.Year != b.Year {
			return a.Year < b.Year
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Scope < b.Scope
	})
	failed := false
	for _, check := range result.Checks {
		failed = failed || !check.Passed
	}
	if failed {
		result.Status = "failed"
	}
	if !failed && result.CompleteYears >= 21 && o.lastDay%365 == 0 && len(o.pairs) == 5 && len(o.years) == 10 && len(result.Unavailable) == 0 {
		result.Status = "passed"
	}
	return result
}

func (o *Observer) annualChecks(year yearRecord) []Check {
	result := []Check{}
	add := func(name, unit, scope string, value, limit float64, relation string, cell int, detail string) {
		valid := value <= limit
		if relation == "at-least" {
			valid = value >= limit
		}
		check := Check{Name: name, Unit: unit, Scope: scope, Value: value, Limit: limit, Relation: relation, Passed: valid, Year: year.year, Detail: detail}
		if cell >= 0 {
			check.Row, check.Col = o.layout.Cells[cell].Row, o.layout.Cells[cell].Col
		}
		result = append(result, check)
	}
	var totalArea int64
	for _, cell := range o.layout.Cells {
		totalArea += cell.AreaM2
	}
	power, _ := new(big.Rat).SetFrac(new(big.Int).Abs(new(big.Int).Set(&year.netRadiation)), new(big.Int).Mul(big.NewInt(totalArea), big.NewInt(31536000))).Float64()
	add("annual.net-radiation", "W/m2-global-area", "global-absolute-net", power, .10, "at-most", -1, "absolute whole-year SW minus outgoing LW")
	for _, flux := range []struct {
		name          string
		request, paid []float64
	}{
		{"rain", year.rainRequest, year.rainPaid}, {"snow", year.snowRequest, year.snowPaid}, {"positive-evaporation", year.evapRequest, year.evapPaid},
	} {
		var request, paid float64
		for cell := range flux.request {
			request += flux.request[cell]
			paid += flux.paid[cell]
		}
		fraction := 1.0
		if request > 0 {
			fraction = paid / request
		}
		add("annual.fulfillment."+flux.name, "fraction", "global", fraction, .5, "at-least", -1, "a zero request is not a process-actuality pass")
	}
	var totalPrecipRequest, totalPrecipPaid float64
	for cell := range year.rainRequest {
		totalPrecipRequest += year.rainRequest[cell] + year.snowRequest[cell]
		totalPrecipPaid += year.rainPaid[cell] + year.snowPaid[cell]
	}
	totalPrecipFraction := 1.0
	if totalPrecipRequest > 0 {
		totalPrecipFraction = totalPrecipPaid / totalPrecipRequest
	}
	add("annual.fulfillment.total-precipitation", "fraction", "global", totalPrecipFraction, .5, "at-least", -1, "P is rain plus snow; reported alongside, not instead of, the independent rain and snow gates")
	n := len(o.layout.Cells)
	for index, cell := range o.layout.Cells {
		if !o.wet[index] {
			continue
		}
		request := year.rainRequest[index] + year.snowRequest[index]
		paid := year.rainPaid[index] + year.snowPaid[index]
		fraction := 0.0
		if request > 0 {
			fraction = paid / request
		}
		add("annual.wet-cell-fulfillment", "fraction", "source-preselected-cell", fraction, .1, "at-least", index, "preselected using the fixed forcing's annual mean precipitation >= 1 mm/day")
		wet, paidWet := 0, 0
		for month, length := range monthLengths {
			monthRequest := year.precipMonthRequest[month*n+index]
			if monthRequest/float64(cell.AreaM2)/float64(length) >= 1 {
				wet++
				if year.precipMonthPaid[month*n+index] >= .1*monthRequest {
					paidWet++
				}
			}
		}
		fraction = 0
		if wet > 0 {
			fraction = float64(paidWet) / float64(wet)
		}
		add("annual.wet-month-coverage", "fraction", "source-preselected-cell", fraction, .5, "at-least", index, "at least half of >=1 mm/day request months must receive 10%")
		if abs32(cell.LatitudeMilliDeg) <= 20000 && cell.BareLandAreaM2() > 0 {
			meanKg := year.annual[10*n+index] * float64(cell.BareLandAreaM2()) / 1000
			fraction = 0
			if o.initialLive[index] > 0 {
				fraction = meanKg / o.initialLive[index]
			} else if meanKg > 0 {
				fraction = 1
			}
			add("annual.wet-tropical-flora-stock", "initial-live fraction", "source-preselected-cell", fraction, .1, "at-least", index, "fixed source wet tropics, fixed bare-land applicability")
			value := 0.0
			if year.assimilation[index] > 0 {
				value = 1
			}
			add("annual.wet-tropical-flora-assimilation", "occurred", "source-preselected-cell", value, 1, "at-least", index, "positive actual carbon fixation is required")
		}
	}
	for hemisphere, name := range []string{"north", "south"} {
		if year.warmWeight[hemisphere] == 0 || year.coldWeight[hemisphere] == 0 {
			continue
		}
		difference := year.warmSum[hemisphere]/year.warmWeight[hemisphere] - year.coldSum[hemisphere]/year.coldWeight[hemisphere]
		add("annual.seasonal-cycle."+name, "K", "30-to-60-degree-area-mean", difference, 1, "at-least", -1, "north warm April-September; south uses the opposite half-year")
	}
	for _, name := range []string{"rain", "snow", "evaporation", "runoff", "fixed-snow-to-sea", "sea-ice-growth", "sea-ice-melt", "carbon-assimilation", "carbon-turnover", "carbon-respiration", "air-heat-transport", "vapor-transport", "sea-heat-transport"} {
		value := 0.0
		if year.process[name] {
			value = 1
		}
		add("annual.actual-process."+name, "occurred", "global", value, 1, "at-least", -1, "a closed but inert world must not pass")
	}
	return result
}

func abs32(value int32) int32 {
	if value < 0 {
		return -value
	}
	return value
}
