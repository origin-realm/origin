package stability

import (
	"math"
	"math/big"
	"math/bits"
)

// count is a signed 128-bit accumulator. Summing 365 int64 source values
// cannot exhaust it; no annual inventory is rounded through float64.
type count struct {
	high int64
	low  uint64
}

func (s *count) add(v int64) {
	low, carry := bits.Add64(s.low, uint64(v), 0)
	sign := int64(0)
	if v < 0 {
		sign = -1
	}
	s.low, s.high = low, s.high+sign+int64(carry)
}

func (s *count) addProduct(value, area int64) {
	negative := value < 0
	unsigned := uint64(value)
	if negative {
		unsigned = -unsigned
	}
	high, low := bits.Mul64(unsigned, uint64(area))
	if negative {
		low, carry := bits.Add64(^low, 1, 0)
		high = ^high + carry
		s.addWords(int64(high), low)
		return
	}
	s.addWords(int64(high), low)
}

func (s *count) addWords(high int64, low uint64) {
	next, carry := bits.Add64(s.low, low, 0)
	s.low = next
	s.high += high + int64(carry)
}
func (s count) integer() *big.Int {
	return new(big.Int).Add(new(big.Int).Lsh(big.NewInt(s.high), 64), new(big.Int).SetUint64(s.low))
}

func (o *Observer) rawValues(day Day) []int64 {
	n := len(o.layout.Cells)
	values := make([]int64, len(o.metrics)*n)
	for i, state := range day.After {
		t := day.Trace[i].Temperature
		raw := []int64{int64(t.AirMK), int64(t.LandMK), int64(t.SeaMK), int64(t.IceMK), state.Water.VaporKg, state.Water.LandLiquidKg, state.Water.SnowKg, state.Water.NonLandSnowKg, state.Water.SeaIceKg, state.Water.OceanLiquidKg, state.Flora.LiveKgC, state.Flora.DetritusKgC}
		if o.v2 {
			raw[6] -= day.AfterIce[i].LandIceSnowKg
		}
		for pool, v := range raw {
			values[pool*n+i] = v
		}
		for extra, pool := range o.config.ExtraPools {
			values[(12+extra)*n+i] = day.ExtraPools[pool.Name][i]
		}
	}
	return values
}

func normalized(value *big.Rat, m metric, cell int) *big.Rat {
	r := new(big.Rat).Set(value)
	if m.kind == "temperature" {
		return r.Quo(r, big.NewRat(1000, 1))
	}
	if m.kind == "carbon" {
		r.Mul(r, big.NewRat(1000, 1))
	}
	return r.Quo(r, new(big.Rat).SetInt64(max(1, m.area[cell])))
}
func exactLimit(m metric, scope int) *big.Rat {
	if m.kind == "temperature" {
		return []*big.Rat{big.NewRat(1, 10), big.NewRat(1, 4), big.NewRat(1, 1)}[scope]
	}
	if m.name == "vapor" {
		return []*big.Rat{big.NewRat(1, 10), big.NewRat(1, 2), big.NewRat(2, 1)}[scope]
	}
	return []*big.Rat{big.NewRat(1, 1), big.NewRat(5, 1), big.NewRat(20, 1)}[scope]
}

func (o *Observer) exactAggregate(name string, m metric, values []*big.Rat, year, previous, month, day int) []Check {
	global, weight := new(big.Rat), int64(0)
	var sums [36]*big.Rat
	var weights [36]int64
	maximum, maxCell := new(big.Rat), -1
	for i, v := range values {
		area := m.area[i]
		if area == 0 {
			continue
		}
		global.Add(global, new(big.Rat).Mul(v, new(big.Rat).SetInt64(area)))
		weight += area
		band := min(35, max(0, int(o.layout.Cells[i].LatitudeMilliDeg+90000)/5000))
		if sums[band] == nil {
			sums[band] = new(big.Rat)
		}
		sums[band].Add(sums[band], new(big.Rat).Mul(v, new(big.Rat).SetInt64(area)))
		weights[band] += area
		if maxCell < 0 || v.Cmp(maximum) > 0 {
			maximum.Set(v)
			maxCell = i
		}
	}
	if weight == 0 {
		return nil
	}
	global.Quo(global, new(big.Rat).SetInt64(weight))
	bandValue, worstBand := new(big.Rat), 0
	for band, sum := range sums {
		if sum != nil {
			sum.Quo(sum, new(big.Rat).SetInt64(weights[band]))
			if sum.Cmp(bandValue) > 0 {
				bandValue.Set(sum)
				worstBand = band
			}
		}
	}
	result := make([]Check, 3)
	for scope, v := range []*big.Rat{global, bandValue, maximum} {
		shown, _ := v.Float64()
		limit := exactLimit(m, scope)
		shownLimit, _ := limit.Float64()
		result[scope] = Check{Name: name, Unit: m.unit, Scope: []string{"global-area-mean-absolute", "worst-five-degree-band", "worst-applicable-cell"}[scope], Value: shown, Limit: shownLimit, Relation: "at-most", Passed: v.Cmp(limit) <= 0, Year: year, PreviousYear: previous, Month: month, Day: day, Detail: "exact=" + v.RatString()}
	}
	result[1].Band = worstBand
	result[2].Row, result[2].Col = o.layout.Cells[maxCell].Row, o.layout.Cells[maxCell].Col
	return result
}

func (o *Observer) compareDailyExact(current, previous []int64, day, year int) {
	n := len(o.layout.Cells)
	for pool, m := range o.metrics {
		if m.kind != "temperature" && m.kind != "water" {
			continue
		}
		delta := make([]*big.Rat, n)
		square, weight := new(big.Rat), int64(0)
		maximum := new(big.Rat)
		maxCell := -1
		for i := range delta {
			d := new(big.Int).Sub(big.NewInt(current[pool*n+i]), big.NewInt(previous[pool*n+i]))
			d.Abs(d)
			delta[i] = normalized(new(big.Rat).SetInt(d), m, i)
			if m.area[i] > 0 {
				square.Add(square, new(big.Rat).Mul(new(big.Rat).Mul(delta[i], delta[i]), new(big.Rat).SetInt64(m.area[i])))
				weight += m.area[i]
				if maxCell < 0 || delta[i].Cmp(maximum) > 0 {
					maximum.Set(delta[i])
					maxCell = i
				}
			}
		}
		if m.kind == "temperature" {
			for _, c := range o.exactAggregate("same-day."+m.name, m, delta, year, year-1, 0, day) {
				put(o.currentPair.checks, c)
			}
		}
		if weight > 0 && (pool == 0 || m.kind == "water") {
			square.Quo(square, new(big.Rat).SetInt64(weight))
			limit := big.NewRat(2, 1)
			if pool == 0 {
				limit = big.NewRat(1, 5)
			}
			shown, _ := square.Float64()
			shownLimit, _ := limit.Float64()
			put(o.currentPair.checks, Check{Name: "same-day-rms." + m.name, Unit: m.unit, Scope: "global-area-rms", Value: math.Sqrt(shown), Limit: shownLimit, Relation: "at-most", Passed: square.Cmp(new(big.Rat).Mul(limit, limit)) <= 0, Year: year, PreviousYear: year - 1, Day: day, Detail: "exact squared RMS=" + square.RatString()})
			if m.kind == "water" {
				shown, _ := maximum.Float64()
				put(o.currentPair.checks, Check{Name: "same-day-maximum." + m.name, Unit: "mm", Scope: "worst-applicable-cell", Value: shown, Limit: 20, Relation: "at-most", Passed: maximum.Cmp(big.NewRat(20, 1)) <= 0, Year: year, PreviousYear: year - 1, Day: day, Row: o.layout.Cells[maxCell].Row, Col: o.layout.Cells[maxCell].Col, Detail: "exact=" + maximum.RatString()})
			}
		}
	}
}

func monthValue(year yearRecord, m metric, pool, cell, month, n, width int, end bool) *big.Rat {
	index := month*width + pool*n + cell
	if end {
		return normalized(new(big.Rat).SetInt64(year.rawEnds[index]), m, cell)
	}
	return normalized(new(big.Rat).SetFrac(year.rawMeans[index].integer(), big.NewInt(int64(monthLengths[month]))), m, cell)
}

func (o *Observer) compareYearsExact(current, previous yearRecord) {
	n, width := len(o.layout.Cells), len(o.metrics)*len(o.layout.Cells)
	for pool, m := range o.metrics {
		for month := 0; month < 12; month++ {
			for _, end := range []bool{false, true} {
				if end && m.kind == "temperature" {
					continue
				}
				name := "month-mean"
				if end {
					name = "month-end"
				}
				values := make([]*big.Rat, n)
				for cell := range values {
					values[cell] = new(big.Rat).Sub(monthValue(current, m, pool, cell, month, n, width, end), monthValue(previous, m, pool, cell, month, n, width, end))
					values[cell].Abs(values[cell])
				}
				for _, c := range o.exactAggregate(name+"."+m.name, m, values, current.year, previous.year, month+1, 0) {
					put(o.currentPair.checks, c)
				}
			}
		}
		values := make([]*big.Rat, n)
		for cell := range values {
			values[cell] = new(big.Rat).Sub(o.exactAmplitude(current, m, pool, cell), o.exactAmplitude(previous, m, pool, cell))
			values[cell].Abs(values[cell])
		}
		for _, c := range o.exactAggregate("annual-amplitude."+m.name, m, values, current.year, previous.year, 0, 0) {
			put(o.currentPair.checks, c)
		}
	}
}

func (o *Observer) exactAmplitude(year yearRecord, m metric, pool, cell int) *big.Rat {
	n, width := len(o.layout.Cells), len(o.metrics)*len(o.layout.Cells)
	if m.kind == "temperature" {
		return normalized(new(big.Rat).SetInt(new(big.Int).Sub(big.NewInt(year.rawMax[pool*n+cell]), big.NewInt(year.rawMin[pool*n+cell]))), m, cell)
	}
	minimum, maximum := monthValue(year, m, pool, cell, 0, n, width, false), monthValue(year, m, pool, cell, 0, n, width, false)
	for month := 1; month < 12; month++ {
		v := monthValue(year, m, pool, cell, month, n, width, false)
		if v.Cmp(minimum) < 0 {
			minimum.Set(v)
		}
		if v.Cmp(maximum) > 0 {
			maximum.Set(v)
		}
	}
	return new(big.Rat).Sub(maximum, minimum)
}

func (o *Observer) trendChecksExact() []Check {
	n, width := len(o.layout.Cells), len(o.metrics)*len(o.layout.Cells)
	result := []Check{}
	last := o.years[len(o.years)-1].year
	for pool, m := range o.metrics {
		for month := 0; month < 12; month++ {
			for _, end := range []bool{false, true} {
				if end && m.kind == "temperature" {
					continue
				}
				name := "month-mean"
				if end {
					name = "month-end"
				}
				values := make([]*big.Rat, n)
				for cell := range values {
					sum := new(big.Rat)
					for k, y := range o.years {
						sum.Add(sum, new(big.Rat).Mul(monthValue(y, m, pool, cell, month, n, width, end), big.NewRat(int64(2*k-9), 1)))
					}
					sum.Mul(sum, big.NewRat(2, 33))
					values[cell] = sum.Abs(sum)
				}
				result = append(result, o.exactAggregate("ten-year-trend."+name+"."+m.name, m, values, last, last-9, month+1, 0)...)
			}
		}
	}
	return result
}
