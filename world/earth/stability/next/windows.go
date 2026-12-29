package nextgate

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
)

func (o *Observer) power(name string, delta *big.Int, year, day int) Check {
	var area int64
	for _, c := range o.plan.Grid.Cells {
		area += c.AreaM2
	}
	numerator := new(big.Int).Abs(new(big.Int).Set(delta))
	denominator := new(big.Int).Mul(big.NewInt(area), big.NewInt(31_536_000))
	value, _ := new(big.Rat).SetFrac(numerator, denominator).Float64()
	return Check{Name: name, Unit: "W/m2-global-area", Scope: "absolute-net", Value: value, Limit: .1, Passed: new(big.Int).Mul(numerator, big.NewInt(10)).Cmp(denominator) <= 0, Year: year, PreviousYear: year - 1, Day: day, Detail: "exact absolute J=" + numerator.String()}
}

func (o *Observer) compareDaily(current, previous *windowDay, doy, year int) {
	n := len(o.plan.Grid.Cells)
	for pool, f := range o.plan.Fields {
		s := o.window.fields[pool]
		if f.Kind == Heat {
			now, old := current.sensible[s.sensible], previous.sensible[s.sensible]
			if now.complete && old.complete {
				// Sum raw J before taking absolute value, exactly as the old
				// sum of cellwise signed differences for this physical pool.
				delta := new(big.Int).Sub(now.stock.integer(), old.stock.integer())
				put(o.currentPair.checks, o.power("same-day-annual-heat."+f.ID, delta, year, doy))
			} else {
				o.missing("annual-heat."+f.ID, "independent cold/sensible pool unavailable")
			}
			continue
		}
		if f.Kind != Water && f.Kind != Temperature {
			continue
		}
		values := make([]*big.Rat, n)
		var squares []*big.Rat
		var weight int64
		maximum := new(big.Rat)
		maxCell := -1
		complete := true
		for cell := 0; cell < n; cell++ {
			if f.AreaM2[cell] == 0 {
				continue
			}
			slot := s.daily + cell
			if !current.cellKnown(slot) || !previous.cellKnown(slot) {
				complete = false
				continue
			}
			d := new(big.Int).Sub(rawInteger(current.raw[slot]), rawInteger(previous.raw[slot]))
			d.Abs(d)
			values[cell] = normalize(d, f, cell)
			if maxCell < 0 || values[cell].Cmp(maximum) > 0 {
				maximum.Set(values[cell])
				maxCell = cell
			}
			if f.Kind == Water || f.Role == "air-temperature" {
				square := new(big.Rat).Mul(values[cell], values[cell])
				squares = append(squares, square.Mul(square, new(big.Rat).SetInt64(f.AreaM2[cell])))
				weight += f.AreaM2[cell]
			}
		}
		if f.Kind == Temperature {
			for _, c := range o.aggregate("same-day", f, values, year, year-1, 0, doy) {
				put(o.currentPair.checks, c)
			}
		}
		if !complete {
			o.missing("same-day."+f.ID, "same calendar-day support incomplete")
			continue
		}
		if weight > 0 {
			limit := big.NewRat(2, 1)
			if f.Kind == Temperature {
				limit = big.NewRat(1, 5)
			}
			square := enclose(squares, weight)
			limitSquared := new(big.Rat).Mul(limit, limit)
			shownLimit, _ := limit.Float64()
			put(o.currentPair.checks, Check{Name: "same-day-rms." + f.ID, Unit: unit(f), Scope: "global-area-rms", Value: square.display(true), Limit: shownLimit, Passed: square.atMost(limitSquared), Year: year, PreviousYear: year - 1, Day: doy, Detail: square.detail()})
		}
		if f.Kind == Water && maxCell >= 0 {
			shown, _ := maximum.Float64()
			put(o.currentPair.checks, Check{Name: "same-day-maximum." + f.ID, Unit: "mm", Scope: "worst-applicable-cell", Value: shown, Limit: 20, Passed: maximum.Cmp(big.NewRat(20, 1)) <= 0, Year: year, PreviousYear: year - 1, Day: doy, Row: o.plan.Grid.Cells[maxCell].Row, Col: o.plan.Grid.Cells[maxCell].Col, Detail: "exact=" + maximum.RatString()})
		}
	}
	if current.completeHeat && previous.completeHeat {
		put(o.currentPair.checks, o.power("same-day-annual-heat.total-sensible-and-phase", new(big.Int).Sub(&current.totalHeat, &previous.totalHeat), year, doy))
	} else {
		o.missing("annual-heat.total", "complete nonduplicated sensible+LvV-LfSolid inventory unavailable")
	}
}

func (o *Observer) monthValue(y yearRecord, pool, cell, month int, end bool) *big.Rat {
	s := o.window.fields[pool]
	if s.monthly < 0 || end && s.monthEnd < 0 {
		return nil
	}
	slot := month*o.window.monthly + s.monthly + cell
	if y.counts[slot] != uint8(months[month]) {
		return nil
	}
	if end {
		endSlot := month*o.window.monthEnd + s.monthEnd + cell
		return normalize(rawInteger(y.ends[endSlot]), o.plan.Fields[pool], cell)
	}
	value := new(big.Rat).SetFrac(y.sums[slot].integer(), big.NewInt(int64(months[month])))
	return value.Mul(value, o.plan.Fields[pool].factor(cell))
}

func (o *Observer) amplitude(y yearRecord, pool, cell int) *big.Rat {
	f := o.plan.Fields[pool]
	for month := 0; month < 12; month++ {
		if o.monthValue(y, pool, cell, month, false) == nil {
			return nil
		}
	}
	if f.Kind == Temperature {
		slot := o.window.fields[pool].extrema + cell
		return normalize(new(big.Int).Sub(rawInteger(y.max[slot]), rawInteger(y.min[slot])), f, cell)
	}
	minimum, maximum := o.monthValue(y, pool, cell, 0, false), o.monthValue(y, pool, cell, 0, false)
	for month := 1; month < 12; month++ {
		v := o.monthValue(y, pool, cell, month, false)
		if v.Cmp(minimum) < 0 {
			minimum.Set(v)
		}
		if v.Cmp(maximum) > 0 {
			maximum.Set(v)
		}
	}
	return maximum.Sub(maximum, minimum)
}

func (o *Observer) compareYears(current, previous yearRecord) {
	n := len(o.plan.Grid.Cells)
	for pool, f := range o.plan.Fields {
		if f.Kind == Heat {
			continue
		}
		for month := 0; month < 12; month++ {
			for _, end := range []bool{false, true} {
				if end && f.Kind == Temperature {
					continue
				}
				values := make([]*big.Rat, n)
				for cell := 0; cell < n; cell++ {
					a, b := o.monthValue(current, pool, cell, month, end), o.monthValue(previous, pool, cell, month, end)
					if a != nil && b != nil {
						values[cell] = new(big.Rat).Sub(a, b)
						values[cell].Abs(values[cell])
					}
				}
				name := "month-mean"
				if end {
					name = "month-end"
				}
				for _, c := range o.aggregate(name, f, values, current.year, previous.year, month+1, 0) {
					put(o.currentPair.checks, c)
				}
			}
		}
		values := make([]*big.Rat, n)
		for cell := 0; cell < n; cell++ {
			a, b := o.amplitude(current, pool, cell), o.amplitude(previous, pool, cell)
			if a != nil && b != nil {
				values[cell] = new(big.Rat).Sub(a, b)
				values[cell].Abs(values[cell])
			}
		}
		for _, c := range o.aggregate("annual-amplitude", f, values, current.year, previous.year, 0, 0) {
			put(o.currentPair.checks, c)
		}
	}
}

func (o *Observer) finishYear() {
	if len(o.years) > 0 {
		o.compareYears(o.current, o.years[len(o.years)-1])
		o.pairs = append(o.pairs, o.currentPair)
		if len(o.pairs) > 5 {
			o.pairs = append([]pairRecord(nil), o.pairs[1:]...)
		}
	}
	o.years = append(o.years, o.current)
	if len(o.years) > 10 {
		o.years = append([]yearRecord(nil), o.years[1:]...)
	}
	o.startYear(o.current.year + 1)
}

func (o *Observer) trends() []Check {
	n := len(o.plan.Grid.Cells)
	last := o.years[len(o.years)-1].year
	var checks []Check
	for pool, f := range o.plan.Fields {
		if f.Kind == Heat {
			continue
		}
		for month := 0; month < 12; month++ {
			for _, end := range []bool{false, true} {
				if end && f.Kind == Temperature {
					continue
				}
				values := make([]*big.Rat, n)
				for cell := 0; cell < n; cell++ {
					terms := make([]*big.Rat, 0, 10)
					for k, y := range o.years {
						v := o.monthValue(y, pool, cell, month, end)
						if v == nil {
							terms = nil
							break
						}
						terms = append(terms, v.Mul(v, big.NewRat(int64(2*k-9), 1)))
					}
					if len(terms) == 10 {
						values[cell] = balanced(terms)
						values[cell].Mul(values[cell], big.NewRat(2, 33))
						values[cell].Abs(values[cell])
					}
				}
				name := "ten-year-trend.month-mean"
				if end {
					name = "ten-year-trend.month-end"
				}
				checks = append(checks, o.aggregate(name, f, values, last, last-9, month+1, 0)...)
			}
		}
	}
	return checks
}

func (o *Observer) Report() Report {
	r := Report{Schema: "origin.earth.next-stability/1", Status: "provisional", RunID: o.plan.RunID, WorldHash: o.plan.WorldHash, SourceSHA256: o.plan.SourceSHA256, ProgramRevision: o.plan.ProgramRevision, Days: o.day, CompleteYears: o.day / 365, Sealed: o.sealed, FinalAnchor: o.lastAnchor, Checks: sorted(o.hard), ProbeMonths: cloneProbeMonths(o.probeHistory), Note: "Locked periodic engineering gate only, not independent climate validation or product acceptance. Missing state/physics evidence is not a zero. Monthly storage and one-year rings only; no full frame journal."}
	r.NativeHead = o.verifiedHead
	if o.co2 != nil {
		proof := *o.co2
		proof.Controls = append([]CO2Control(nil), proof.Controls...)
		r.PlantCO2 = &proof
	}
	r.CutoffStateSHA256 = o.lastReceipt.StateSHA256
	r.PhysicsSHA256 = o.plan.PhysicsSHA256
	r.PlanSHA256 = o.planSHA256
	r.WaterMonths = o.waterMonths()
	r.Limits = o.limitSummaries()
	if len(o.years) >= 5 {
		window := o.years[len(o.years)-5:]
		r.WindowFirstDay = (window[0].year-1)*365 + 1
		r.WindowLastDay = window[4].year * 365
		r.WindowStartAnchor = window[0].startAnchor
		r.WindowEndAnchor = window[4].endAnchor
	}
	for _, pair := range o.pairs {
		for _, c := range sorted(pair.checks) {
			if (strings.HasPrefix(c.Name, "same-day-rms.") || strings.HasPrefix(c.Name, "same-day-maximum.")) && pair.year != o.pairs[len(o.pairs)-1].year {
				continue
			}
			r.Checks = append(r.Checks, c)
		}
	}
	if len(o.years) == 10 {
		r.Checks = append(r.Checks, o.trends()...)
	}
	for _, year := range o.years[max(0, len(o.years)-5):] {
		r.Checks = append(r.Checks, o.annual(year)...)
	}
	for id, reason := range o.unavailable {
		r.Unavailable = append(r.Unavailable, id+": "+reason)
	}
	sort.Strings(r.Unavailable)
	if o.plan.Capabilities["true-surface-SST"] == "" {
		r.UnavailableDiagnostics = append(r.UnavailableDiagnostics, "true SST: unavailable; the actual nonempty wet-column liquid temperature is only a mixed-layer proxy")
	}
	sort.SliceStable(r.Checks, func(i, j int) bool {
		a, b := r.Checks[i], r.Checks[j]
		if a.Year != b.Year {
			return a.Year < b.Year
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Month != b.Month {
			return a.Month < b.Month
		}
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		return a.Band < b.Band
	})
	if !o.sealed {
		return r
	}
	for i := range r.ProbeMonths {
		r.ProbeMonths[i].Provisional = false
	}
	r.Status = "incomplete"
	failed := false
	for _, c := range r.Checks {
		failed = failed || !c.Passed
	}
	if failed {
		r.Status = "failed"
	} else if o.day >= 7665 && o.day%365 == 0 && len(o.pairs) == 5 && len(o.years) == 10 && len(r.Unavailable) == 0 {
		r.Status = "passed"
	}
	return r
}

func (o *Observer) annualRoleSum(y yearRecord, role string, cell int) (*big.Int, bool) {
	sum := new(big.Int)
	found := false
	for pool, f := range o.plan.Fields {
		if f.Role != role || f.Kind == Temperature {
			continue
		}
		s := o.window.fields[pool]
		if s.monthly < 0 {
			return nil, false
		}
		found = true
		for month := 0; month < 12; month++ {
			slot := month*o.window.monthly + s.monthly + cell
			if y.counts[slot] != uint8(months[month]) {
				return nil, false
			}
			sum.Add(sum, y.sums[slot].integer())
		}
	}
	return sum, found
}

func fractionCheck(name string, request, paid *big.Int, multiplier int64, year, cell int) Check {
	value := 1.0
	detail := "no request; process occurrence checked separately"
	if request.Sign() > 0 {
		ratio := new(big.Rat).SetFrac(paid, request)
		value, _ = ratio.Float64()
		detail = "exact paid/request=" + ratio.RatString()
	}
	return Check{Name: name, Unit: "fraction", Scope: "global", Value: value, Limit: 1 / float64(multiplier), Passed: new(big.Int).Mul(paid, big.NewInt(multiplier)).Cmp(request) >= 0, Year: year, Detail: detail}
}

func (o *Observer) annual(y yearRecord) []Check {
	radiation := o.power("annual.net-radiation", new(big.Int).Sub(&y.absorbed, &y.outgoing), y.year, 0)
	radiation.PreviousYear = 0
	checks := []Check{radiation}
	n := len(o.plan.Grid.Cells)
	var totalRequest, totalPaid big.Int
	for component, name := range []string{"rain", "snow", "positive-evaporation"} {
		req, paid := new(big.Int), new(big.Int)
		for cell := 0; cell < n; cell++ {
			req.Add(req, y.requests[2*component][cell].integer())
			paid.Add(paid, y.requests[2*component+1][cell].integer())
		}
		checks = append(checks, fractionCheck("annual.fulfillment."+name, req, paid, 2, y.year, -1))
		if component < 2 {
			totalRequest.Add(&totalRequest, req)
			totalPaid.Add(&totalPaid, paid)
		}
	}
	checks = append(checks, fractionCheck("annual.fulfillment.total-precipitation", &totalRequest, &totalPaid, 2, y.year, -1))
	for cell, g := range o.plan.Grid.Cells {
		if !o.wet[cell] {
			continue
		}
		req := new(big.Int).Add(y.requests[0][cell].integer(), y.requests[2][cell].integer())
		paid := new(big.Int).Add(y.requests[1][cell].integer(), y.requests[3][cell].integer())
		c := fractionCheck("annual.wet-cell-fulfillment", req, paid, 10, y.year, cell)
		c.Scope = "source-preselected-cell"
		c.Row, c.Col = g.Row, g.Col
		checks = append(checks, c)
		wet, fulfilled := 0, 0
		for month, length := range months {
			r, p := y.precip[0][month*n+cell].integer(), y.precip[1][month*n+cell].integer()
			if r.Cmp(new(big.Int).Mul(big.NewInt(g.AreaM2), big.NewInt(int64(length)))) >= 0 {
				wet++
				if new(big.Int).Mul(p, big.NewInt(10)).Cmp(r) >= 0 {
					fulfilled++
				}
			}
		}
		value := 0.0
		if wet > 0 {
			value = float64(fulfilled) / float64(wet)
		}
		checks = append(checks, Check{Name: "annual.wet-month-coverage", Unit: "fraction", Scope: "source-preselected-cell", Value: value, Limit: .5, Passed: wet > 0 && fulfilled*2 >= wet, Year: y.year, Row: g.Row, Col: g.Col})
		if abs(g.LatitudeMilliDeg) <= 20000 && g.BareLandAreaM2() > 0 {
			live, known := o.annualRoleSum(y, "live-carbon", cell)
			if !known {
				o.missing("annual.live-carbon", "true complete live-stock year unavailable")
				continue
			}
			passed := new(big.Int).Mul(live, big.NewInt(10)).Cmp(new(big.Int).Mul(o.initialLive[cell], big.NewInt(365))) >= 0
			fraction := 0.0
			if o.initialLive[cell].Sign() > 0 {
				fraction, _ = new(big.Rat).SetFrac(live, new(big.Int).Mul(o.initialLive[cell], big.NewInt(365))).Float64()
			}
			positive := y.assimilation[cell].integer().Sign() > 0
			occurred := 0.0
			if positive {
				occurred = 1
			}
			checks = append(checks, Check{Name: "annual.wet-tropical-live-stock", Unit: "initial live fraction", Limit: .1, Value: fraction, Scope: "source-preselected-cell", Passed: passed, Year: y.year, Row: g.Row, Col: g.Col, Detail: "10*sum daily live kgC >= 365*actual initial kgC"}, Check{Name: "annual.wet-tropical-positive-assimilation", Unit: "occurred", Limit: 1, Value: occurred, Scope: "source-preselected-cell", Passed: positive, Year: y.year, Row: g.Row, Col: g.Col})
		}
	}
	for _, name := range requiredProcesses {
		value := 0.0
		if y.occurred[name] {
			value = 1
		}
		checks = append(checks, Check{Name: "annual.actual-process." + name, Unit: "occurred", Limit: 1, Value: value, Scope: "global", Passed: y.occurred[name], Year: y.year})
	}
	for hemisphere := 0; hemisphere < 2; hemisphere++ {
		var terms []*big.Rat
		var area int64
		for pool, f := range o.plan.Fields {
			if f.Role != "air-temperature" {
				continue
			}
			for cell, g := range o.plan.Grid.Cells {
				if abs(g.LatitudeMilliDeg) < 30000 || abs(g.LatitudeMilliDeg) > 60000 || (g.LatitudeMilliDeg < 0) != (hemisphere == 1) {
					continue
				}
				warm, cold := new(big.Rat), new(big.Rat)
				warmDays, coldDays := int64(0), int64(0)
				complete := true
				for month, length := range months {
					v := o.monthValue(y, pool, cell, month, false)
					if v == nil {
						complete = false
						break
					}
					v.Mul(v, new(big.Rat).SetInt64(int64(length)))
					isWarm := month >= 3 && month <= 8
					if hemisphere == 1 {
						isWarm = !isWarm
					}
					if isWarm {
						warm.Add(warm, v)
						warmDays += int64(length)
					} else {
						cold.Add(cold, v)
						coldDays += int64(length)
					}
				}
				if !complete {
					o.missing("annual.seasonal-cycle", "actual final-C temperature day support incomplete")
					continue
				}
				warm.Quo(warm, big.NewRat(warmDays, 1))
				cold.Quo(cold, big.NewRat(coldDays, 1))
				terms = append(terms, new(big.Rat).Mul(new(big.Rat).Sub(warm, cold), new(big.Rat).SetInt64(g.AreaM2)))
				area += g.AreaM2
			}
		}
		if area == 0 {
			o.missing("domain.seasonal-cycle", "required hemisphere 30-60 degree domain absent")
			continue
		}
		sum := enclose(terms, area)
		checks = append(checks, Check{Name: fmt.Sprintf("annual.seasonal-cycle.%d", hemisphere), Unit: "K", Scope: "30-to-60-degree-area-mean", Value: sum.display(false), Limit: 1, Passed: sum.atLeast(big.NewRat(1, 1)), Year: y.year, Detail: sum.detail()})
	}
	return checks
}
