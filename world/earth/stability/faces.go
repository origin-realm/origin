package stability

import (
	"math/big"
)

func (o *Observer) inspectFaces(day Day) []Check {
	n := len(o.layout.Cells)
	air, vapor, sea, liquid := make([]*big.Int, n), make([]*big.Int, n), make([]*big.Int, n), make([]*big.Int, n)
	for cell, geometry := range o.layout.Cells {
		trace := day.Trace[cell]
		air[cell] = new(big.Int).Add(joules(trace.Radiated.State.Air, geometry.AreaM2), joules(trace.Emitted.Day.Latent.Air, geometry.AreaM2))
		vapor[cell] = big.NewInt(trace.Emitted.Day.State.VaporKg)
		sea[cell] = new(big.Int).Add(joules(trace.Radiated.State.Sea, geometry.AreaM2), joules(trace.Emitted.Day.Latent.Sea, geometry.AreaM2))
		liquid[cell] = big.NewInt(trace.Emitted.Day.State.OceanLiquidKg)
	}
	valid, shape, duplicate := true, true, false
	seenAir, seenSea := make(map[[2]int]bool), make(map[[2]int]bool)
	apply := func(from, to int, quantity *big.Int, states []*big.Int, ocean bool) {
		if from < 0 || to >= n || from >= to || !o.neighbors(from, to) {
			shape = false
			return
		}
		if ocean && (o.layout.Cells[from].OceanAreaM2() == 0 || o.layout.Cells[to].OceanAreaM2() == 0) {
			shape = false
		}
		states[from].Sub(states[from], quantity)
		states[to].Add(states[to], quantity)
	}
	for _, face := range day.AirFaces {
		key := [2]int{face.From, face.To}
		duplicate = duplicate || seenAir[key]
		seenAir[key] = true
		apply(face.From, face.To, wide(face.DryAirJ), air, false)
		apply(face.From, face.To, big.NewInt(face.VaporKg), vapor, false)
	}
	for _, face := range day.SeaFaces {
		key := [2]int{face.From, face.To}
		duplicate = duplicate || seenSea[key]
		seenSea[key] = true
		apply(face.From, face.To, wide(face.J), sea, true)
		apply(face.From, face.To, big.NewInt(face.LiquidKg), liquid, true)
	}
	for cell, geometry := range o.layout.Cells {
		trace := day.Trace[cell]
		valid = valid && air[cell].Cmp(joules(trace.AirAfter, geometry.AreaM2)) == 0 && vapor[cell].Cmp(big.NewInt(trace.VaporAfterKg)) == 0
		valid = valid && sea[cell].Cmp(joules(trace.SeaAfter, geometry.AreaM2)) == 0 && liquid[cell].Cmp(big.NewInt(trace.SeaLiquidAfterKg)) == 0
	}
	year, doy, _, _ := dateOf(day.Receipt.Day)
	result := make([]Check, 0, 3)
	for _, sample := range []struct {
		name   string
		valid  bool
		detail string
	}{
		{"daily.faces.adjacent-canonical", shape, "periodic longitude, no through-pole face, wet sea endpoints"},
		{"daily.faces.once-per-pair", !duplicate, "one whole-day net face record, each debit and credit applied once"},
		{"daily.faces.applied-pairs", valid, "independently reconstructed air, vapor, sea heat and sea liquid equal actual post-transport states; vapor enthalpy follows the same mass"},
	} {
		value := 0.0
		if !sample.valid {
			value = 1
		}
		result = append(result, Check{Name: sample.name, Unit: "violations", Scope: "all-days", Value: value, Limit: 0, Relation: "equal", Passed: sample.valid, Year: year, Day: doy, Detail: sample.detail})
	}
	return result
}

func (o *Observer) neighbors(from, to int) bool {
	a, b := o.layout.Cells[from], o.layout.Cells[to]
	if a.Col == b.Col && (a.Row+1 == b.Row || b.Row+1 == a.Row) {
		return true
	}
	return a.Row == b.Row && (a.Col+1 == b.Col || b.Col+1 == a.Col || a.Col == 0 && b.Col == o.layout.Cols-1 || b.Col == 0 && a.Col == o.layout.Cols-1)
}

func (o *Observer) compareAnnualHeat(totals [11]*big.Int, doy, year int) {
	globalArea := int64(0)
	for _, cell := range o.layout.Cells {
		globalArea += cell.AreaM2
	}
	for pool, name := range [...]string{"air", "bare-land", "sea", "fixed-ice", "bare-snow-cold", "land-ice-snow-cold", "shelf-snow-cold", "land-smb-cold", "shelf-smb-cold", "iceberg-cold", "total-sensible-and-latent"} {
		old := o.heatRing[doy-1][pool]
		if old == nil {
			continue
		}
		delta := new(big.Int).Sub(totals[pool], old)
		delta.Abs(delta)
		power, _ := new(big.Rat).SetFrac(delta, new(big.Int).Mul(big.NewInt(globalArea), big.NewInt(31536000))).Float64()
		put(o.currentPair.checks, Check{Name: "same-day-annual-net-heat." + name, Unit: "W/m2-global-area", Scope: "global-absolute-net", Value: power, Limit: .10, Relation: "at-most", Passed: powerWithin(delta, globalArea), Year: year, PreviousYear: year - 1, Day: doy, Detail: "exact absolute joules=" + delta.String()})
	}
}
