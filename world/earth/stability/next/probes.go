package nextgate

import (
	"math/big"
	"slices"
	"sort"

	"github.com/origin-realm/origin/chronos"
)

var probeCells = [4]int{1671, 1823, 1601, 2198}

func SelectedProbeCells() [4]int { return probeCells }

type ProbeValue struct {
	Available       bool
	Decimal, Source string
}
type ProbeSample struct {
	Cell   int
	Fields map[string]ProbeValue
}
type ProbeTerm struct {
	ID, Unit, Sign          string
	KnownDays, ExpectedDays int
	Sum                     *string
	ObservedPartialSum      string
}
type ProbeMonth struct {
	Year, Month, Cell                               int
	RunID, WorldHash, SourceSHA256, ProgramRevision string
	FirstDay, LastDay                               int
	StartAnchor, EndAnchor                          chronos.PrefixAnchor
	StartStateSHA256, EndStateSHA256                string
	Provisional                                     bool
	OpeningH, ClosingH                              *string
	Terms                                           []ProbeTerm
	AirSensibleResidualJ                            *string
	Unavailable                                     []string
}

func cloneProbeMonths(history []ProbeMonth) []ProbeMonth {
	copyString := func(s *string) *string {
		if s == nil {
			return nil
		}
		value := *s
		return &value
	}
	months := append([]ProbeMonth(nil), history...)
	for i := range months {
		month := &months[i]
		month.OpeningH = copyString(month.OpeningH)
		month.ClosingH = copyString(month.ClosingH)
		month.AirSensibleResidualJ = copyString(month.AirSensibleResidualJ)
		month.Unavailable = slices.Clone(month.Unavailable)
		month.Terms = slices.Clone(month.Terms)
		for j := range month.Terms {
			month.Terms[j].Sum = copyString(month.Terms[j].Sum)
		}
	}
	return months
}

type probeAccum struct {
	opening, closing       *big.Int
	stockDays              int
	terms                  map[string]*probeTermAccum
	firstDay, lastDay      int
	startAnchor, endAnchor chronos.PrefixAnchor
	startSHA, endSHA       string
}
type probeTermAccum struct {
	total big.Int
	days  int
}

var airTerms = map[string]int64{
	"air.sw_in": 1, "air.lw_out": -1,
	"dry.lw_land_into_air": 1, "dry.lw_fixed_into_air": 1,
	"dry.sensible_land_into_air": 1, "dry.sensible_fixed_into_air": 1,
	"wet.lw_into_air": 1, "wet.sensible_into_air": 1, "wet.evap_sensible_into_air": 1, "wet.quantization_refund": 1,
	"phase.dry_actual_into_air": 1, "phase.wet_accepted_into_air": 1,
	"cloud.actual_delta_air": 1, "face.dry_into_air": 1,
}
var displayOnlyTerms = map[string]string{
	"face.vapor_kg":             "kg/day; +into cell, latent counterpart separate from air sensible",
	"radiation.sw_absorbed_j":   "J/day; whole column, NOT an air-only credit",
	"radiation.lw_out_j":        "J/day; whole column positive out, NOT an air-only debit",
	"wet.legacy_air_sensible_j": "J/day; cross-check only, never added alongside its split",
}

func (o *Observer) observeProbes(day Day, month int) {
	air := -1
	for i, f := range o.plan.Fields {
		if f.Role == "air-sensible" {
			air = i
			break
		}
	}
	byCell := make(map[int]ProbeSample, len(day.Probes))
	for _, sample := range day.Probes {
		if _, duplicate := byCell[sample.Cell]; duplicate {
			o.missing("probe.duplicate", "duplicate selected-cell observation")
			continue
		}
		byCell[sample.Cell] = sample
	}
	for _, cell := range probeCells {
		if cell >= len(o.plan.Grid.Cells) {
			continue
		}
		key := month*len(probeCells) + probeCellIndex(cell)
		if o.probes[key] == nil {
			o.probes[key] = &probeAccum{terms: make(map[string]*probeTermAccum)}
		}
		p := o.probes[key]
		if p.firstDay == 0 {
			p.firstDay = day.Receipt.Day
			p.startAnchor = o.lastAnchor
			p.startSHA = o.lastReceipt.StateSHA256
		}
		p.lastDay = day.Receipt.Day
		p.endAnchor = day.Anchor
		p.endSHA = day.Receipt.StateSHA256
		if air >= 0 {
			before, oldOK := o.plan.Fields[air].raw(day.Before, cell)
			after, newOK := o.plan.Fields[air].raw(day.After, cell)
			if oldOK && newOK {
				if p.opening == nil {
					p.opening = rawInteger(before)
				}
				p.closing = rawInteger(after)
				p.stockDays++
			}
		}
		for id, value := range byCell[cell].Fields {
			if _, flow := airTerms[id]; !flow {
				if _, display := displayOnlyTerms[id]; !display {
					continue
				}
			}
			if !value.Available || value.Source == "" {
				continue
			}
			n, ok := new(big.Int).SetString(value.Decimal, 10)
			if !ok || n.String() != value.Decimal {
				o.missing("probe.number", "noncanonical exact probe integer")
				continue
			}
			if p.terms[id] == nil {
				p.terms[id] = new(probeTermAccum)
			}
			p.terms[id].total.Add(&p.terms[id].total, n)
			p.terms[id].days++
		}
	}
}

func probeCellIndex(cell int) int {
	for i, value := range probeCells {
		if value == cell {
			return i
		}
	}
	return -1
}
func copyString(s string) *string { return &s }

func (o *Observer) finishProbeMonth(year, month int) {
	for _, cell := range probeCells {
		if cell >= len(o.plan.Grid.Cells) {
			continue
		}
		p := o.probes[month*len(probeCells)+probeCellIndex(cell)]
		row := ProbeMonth{Year: year, Month: month + 1, Cell: cell}
		row.RunID, row.WorldHash, row.SourceSHA256, row.ProgramRevision = o.plan.RunID, o.plan.WorldHash, o.plan.SourceSHA256, o.plan.ProgramRevision
		row.Provisional = true
		if p == nil {
			row.Unavailable = append(row.Unavailable, "all selected-cell receipts missing")
			o.probeHistory = append(o.probeHistory, row)
			continue
		}
		row.FirstDay, row.LastDay, row.StartAnchor, row.EndAnchor, row.StartStateSHA256, row.EndStateSHA256 = p.firstDay, p.lastDay, p.startAnchor, p.endAnchor, p.startSHA, p.endSHA
		complete := p.stockDays == months[month]
		if complete && p.opening != nil && p.closing != nil {
			row.OpeningH = copyString(p.opening.String())
			row.ClosingH = copyString(p.closing.String())
		} else {
			row.Unavailable = append(row.Unavailable, "actual final-C opening/closing H support incomplete")
		}
		ids := make([]string, 0, len(airTerms)+len(displayOnlyTerms))
		for id := range airTerms {
			ids = append(ids, id)
		}
		for id := range displayOnlyTerms {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		net := new(big.Int)
		for _, id := range ids {
			term := ProbeTerm{ID: id, Unit: "J/day summed to J/month", ExpectedDays: months[month], Sign: "+into air sensible"}
			if sign, flow := airTerms[id]; flow && sign < 0 {
				term.Sign = "positive out of air sensible"
			}
			if detail, display := displayOnlyTerms[id]; display {
				term.Sign = detail
				if id == "face.vapor_kg" {
					term.Unit = "kg/day summed to kg/month"
				}
			}
			acc := p.terms[id]
			if acc != nil {
				term.KnownDays = acc.days
				term.ObservedPartialSum = acc.total.String()
			}
			if acc != nil && acc.days == months[month] {
				term.Sum = copyString(acc.total.String())
				if sign, flow := airTerms[id]; flow {
					net.Add(net, new(big.Int).Mul(&acc.total, big.NewInt(sign)))
				}
			} else if _, flow := airTerms[id]; flow {
				complete = false
				row.Unavailable = append(row.Unavailable, id)
			}
			row.Terms = append(row.Terms, term)
		}
		if complete {
			residual := new(big.Int).Sub(new(big.Int).Sub(p.closing, p.opening), net)
			row.AirSensibleResidualJ = copyString(residual.String())
		}
		o.probeHistory = append(o.probeHistory, row)
	}
	// Bounded compact history, not a second daily field archive.
	first := 0
	for first < len(o.probeHistory) && o.probeHistory[first].Year < year-9 {
		first++
	}
	if first > 0 {
		o.probeHistory = append([]ProbeMonth(nil), o.probeHistory[first:]...)
	}
}
