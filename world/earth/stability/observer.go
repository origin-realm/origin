package stability

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"sort"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
)

const daysPerYear = 365

var monthLengths = [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

type metric struct {
	name, unit, kind string
	area             []int64
}

type yearRecord struct {
	year                       int
	startAnchor, endAnchor     chronos.PrefixAnchor
	means, ends, amplitude     []float64
	rawMeans                   []count
	rawEnds, rawMin, rawMax    []int64
	rawAnnual                  []count
	requests                   [6][]count
	precipRequests             [2][]count
	assimilationRaw            []count
	warmRaw, coldRaw           [2]count
	warmAreaDays, coldAreaDays [2]int64
	annual                     []float64
	rainRequest, rainPaid      []float64
	snowRequest, snowPaid      []float64
	evapRequest, evapPaid      []float64
	precipMonthRequest         []float64
	precipMonthPaid            []float64
	assimilation               []float64
	iceCoverMonthMean          []float64
	process                    map[string]bool
	warmSum, coldSum           [2]float64
	warmWeight, coldWeight     [2]float64
	netRadiation               big.Int
}

type pairRecord struct {
	year   int
	checks map[string]Check
}

type Observer struct {
	layout                     model.Grid
	v2                         bool
	config                     Config
	metrics                    []metric
	initialExtra               map[string][]int64
	initialLive                []float64
	initialLiveRaw             []int64
	forcing                    func(cell, month int) model.Forcing
	forcingFields              []model.Forcing
	wet                        []bool
	lastDay                    int
	lastHash                   string
	lastAnchor                 chronos.PrefixAnchor
	lastReceipt                model.DayReceipt
	proofDigest                string
	unavailable                map[string]bool
	hard                       map[string]Check
	dailyRing                  []int64
	monthRaw                   []count
	annualRawMin, annualRawMax []int64
	heatRing                   [daysPerYear][11]*big.Int
	monthSum                   []float64
	annualSum                  []float64
	annualMin                  []float64
	annualMax                  []float64
	current                    yearRecord
	currentPair                pairRecord
	years                      []yearRecord
	pairs                      []pairRecord
}

// New fixes the domains and reference forcing before any observed result.
// The fixed gate is a five-degree global diagnostic: a larger grid is refused
// rather than allocating a multigigabyte daily history ring accidentally.
func New(layout model.Grid, initial []model.CellState, forcing func(cell, month int) model.Forcing, config Config) (*Observer, error) {
	n := len(layout.Cells)
	if n == 0 || n > 36*72 || layout.Rows*layout.Cols != n || len(initial) != n || forcing == nil {
		return nil, errors.New("stability: a complete at-most-five-degree-sized grid, initial state and fixed forcing are required")
	}
	if config.RunID == "" || config.SourceSHA256 == "" || config.InitialAnchor.Position < 1 {
		return nil, errors.New("stability: run identity, source identity and native initial anchor are required")
	}
	config.ExtraPools = append([]ExtraPool(nil), config.ExtraPools...)
	for index := range config.ExtraPools {
		config.ExtraPools[index].AreaM2 = append([]int64(nil), config.ExtraPools[index].AreaM2...)
		config.ExtraPools[index].Initial = append([]int64(nil), config.ExtraPools[index].Initial...)
	}
	o := &Observer{layout: layout, config: config,
		initialExtra: make(map[string][]int64), unavailable: make(map[string]bool), hard: make(map[string]Check),
		lastAnchor: config.InitialAnchor, proofDigest: hex.EncodeToString(make([]byte, sha256.Size))}
	o.layout.Cells = append([]model.Cell(nil), layout.Cells...)
	for index, cell := range layout.Cells {
		if cell.AreaM2 <= 0 || cell.AreaM2 >= 1<<39 || cell.Row < 0 || cell.Col < 0 || cell.Row >= layout.Rows || cell.Col >= layout.Cols || cell.Row*layout.Cols+cell.Col != index {
			return nil, fmt.Errorf("stability: invalid row-major geometry at cell %d", index)
		}
		state := initial[index]
		for _, amount := range []int64{state.Water.VaporKg, state.Water.SnowKg, state.Water.NonLandSnowKg, state.Water.LandLiquidKg, state.Water.OceanLiquidKg, state.Water.SeaIceKg, state.Flora.LiveKgC, state.Flora.DetritusKgC} {
			if amount < 0 {
				return nil, fmt.Errorf("stability: negative initial inventory at cell %d", index)
			}
		}
		if state.Water.PrecipRem < 0 || state.Water.PrecipRem >= 1e9 || state.Water.SnowfallRem < 0 || state.Water.SnowfallRem >= 1e9 || state.Water.EvapRem <= -1e9 || state.Water.EvapRem >= 1e9 {
			return nil, fmt.Errorf("stability: noncanonical initial forcing carry at cell %d", index)
		}
		for _, energy := range []model.Energy{state.Heat.Air, state.Heat.Land, state.Heat.Ice, state.Heat.Sea} {
			if energy.RemJ < 0 || energy.RemJ >= cell.AreaM2 {
				return nil, fmt.Errorf("stability: noncanonical initial heat at cell %d", index)
			}
		}
	}
	if err := o.buildMetrics(config.ExtraPools); err != nil {
		return nil, err
	}
	o.initialLive = make([]float64, n)
	o.initialLiveRaw = make([]int64, n)
	o.forcingFields = make([]model.Forcing, n*12)
	o.wet = make([]bool, n)
	for index, cell := range layout.Cells {
		o.initialLive[index] = float64(initial[index].Flora.LiveKgC)
		o.initialLiveRaw[index] = initial[index].Flora.LiveKgC
		var annual int64
		for month, length := range monthLengths {
			f := forcing(index, month)
			o.forcingFields[month*n+index] = f
			if f.PR < 0 || f.PRSN < 0 {
				return nil, fmt.Errorf("stability: negative precipitation forcing at cell %d month %d", index, month+1)
			}
			annual += int64(f.PR) * int64(length) * 86400
		}
		o.wet[index] = annual >= 365_000_000_000
		_ = cell
	}
	o.forcing = func(cell, month int) model.Forcing { return o.forcingFields[month*n+cell] }
	o.lastHash = stateDigest(initial)
	width := len(o.metrics) * n
	o.dailyRing = make([]int64, daysPerYear*width)
	o.monthRaw = make([]count, width)
	o.annualRawMin = make([]int64, width)
	o.annualRawMax = make([]int64, width)
	o.monthSum, o.annualSum = make([]float64, width), make([]float64, width)
	o.annualMin, o.annualMax = make([]float64, width), make([]float64, width)
	o.startYear(1)
	o.checkPhysics()
	o.checkFullDomain()
	return o, nil
}

func (o *Observer) startYear(year int) {
	n, width := len(o.layout.Cells), len(o.metrics)*len(o.layout.Cells)
	o.current = yearRecord{year: year, means: make([]float64, 12*width), ends: make([]float64, 12*width), amplitude: make([]float64, width), annual: make([]float64, width),
		rainRequest: make([]float64, n), rainPaid: make([]float64, n), snowRequest: make([]float64, n), snowPaid: make([]float64, n),
		evapRequest: make([]float64, n), evapPaid: make([]float64, n), precipMonthRequest: make([]float64, 12*n), precipMonthPaid: make([]float64, 12*n),
		assimilation: make([]float64, n), process: make(map[string]bool)}
	o.current.iceCoverMonthMean = make([]float64, 12*n)
	o.current.rawMeans = make([]count, 12*width)
	o.current.rawAnnual = make([]count, width)
	for i := range o.current.requests {
		o.current.requests[i] = make([]count, n)
	}
	for i := range o.current.precipRequests {
		o.current.precipRequests[i] = make([]count, 12*n)
	}
	o.current.assimilationRaw = make([]count, n)
	o.current.rawEnds = make([]int64, 12*width)
	o.current.rawMin = make([]int64, width)
	o.current.rawMax = make([]int64, width)
	clear(o.monthSum)
	clear(o.annualSum)
	for index := range o.annualMin {
		o.annualMin[index], o.annualMax[index] = math.Inf(1), math.Inf(-1)
	}
	clear(o.monthRaw)
	for i := range o.annualRawMin {
		o.annualRawMin[i] = math.MaxInt64
		o.annualRawMax[i] = math.MinInt64
	}
	o.currentPair = pairRecord{year: year, checks: make(map[string]Check)}
}

// Observe consumes a committed day once. Repeating the exact same native
// receipt and anchor is idempotent. Invalid identity/order/shape is rejected
// before altering the rolling windows. Physical gate failures are retained
// and observation continues so that the report does not hide later days.
func (o *Observer) Observe(day Day) error {
	if day.RunID != o.config.RunID {
		return errors.New("stability: foreign run")
	}
	if day.Receipt.Day == o.lastDay && day.Anchor == o.lastAnchor && sameReceipt(day.Receipt, o.lastReceipt) {
		if len(day.After) != len(o.layout.Cells) || o.digest(day.After, day.AfterIce) != day.Receipt.StateSHA256 || !auditMatches(day.Audit, day.Receipt.Budget) {
			return errors.New("stability: repeated ACK has conflicting diagnostic evidence")
		}
		return nil
	}
	if day.RunID != o.config.RunID || day.Receipt.Day != o.lastDay+1 || day.Anchor.Position <= o.lastAnchor.Position {
		return errors.New("stability: day is not the next committed cut of this run")
	}
	n := len(o.layout.Cells)
	if len(day.Before) != n || len(day.After) != n || len(day.Trace) != n {
		return errors.New("stability: daily inventories and process trace must cover every cell")
	}
	if o.digest(day.Before, day.BeforeIce) != o.lastHash || o.digest(day.After, day.AfterIce) != day.Receipt.StateSHA256 {
		return errors.New("stability: supplied cell fields differ from the previous or current native state digest")
	}
	if o.v2 {
		if len(day.BeforeIce) != n || len(day.AfterIce) != n {
			return errors.New("stability: complete V2 ice state is required")
		}
		o.populateV2Pools(&day)
	}
	for _, pool := range o.config.ExtraPools {
		if len(day.ExtraPools[pool.Name]) != n {
			return fmt.Errorf("stability: extra pool %s is missing or incomplete", pool.Name)
		}
	}
	if len(day.Drivers) != 0 && len(day.Drivers) != n || len(day.SeaIceCoverPPM) != 0 && len(day.SeaIceCoverPPM) != n {
		return errors.New("stability: optional driver/cover fields must be absent or complete")
	}
	if len(day.DynamicIce) != 0 && len(day.DynamicIce) != n {
		return errors.New("stability: physical dynamic-ice geometry must be absent or complete")
	}
	iceEvidenceUnavailable := false
	if len(day.DynamicIce) != 0 {
		if o.config.VerifyDynamicIce == nil {
			iceEvidenceUnavailable = true
		} else if err := o.config.VerifyDynamicIce(IceEvidenceBinding{
			SourceSHA256: o.config.SourceSHA256, WorldHash: o.config.WorldHash, ProgramRevision: o.config.ProgramRevision,
			Day: day.Receipt.Day, StateSHA256: day.Receipt.StateSHA256, Anchor: day.Anchor,
			DensityKgM3: o.config.SeaIceDensityKgM3, Geometry: day.DynamicIce,
		}); err != nil {
			iceEvidenceUnavailable = true
		}
		if iceEvidenceUnavailable {
			// Do not turn an unverified caller partition into a physical
			// thickness or coverage measurement. A separately reproduced
			// modeled combined-cover PPM field can still be observed.
			day.DynamicIce = nil
		}
	}
	exact, totals, hard := o.inspectExact(day)
	proof := dailyProof{Day: day.Receipt.Day, StateSHA256: day.Receipt.StateSHA256, Anchor: day.Anchor, Exact: exact, PriorSHA256: o.proofDigest}
	encoded, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	if o.config.Proof != nil {
		line := append(append([]byte(nil), encoded...), '\n')
		written, err := o.config.Proof.Write(line)
		if err != nil || written != len(line) {
			return fmt.Errorf("stability: day %d is already committed but its diagnostic proof was not fully written: %w", day.Receipt.Day, errors.Join(err, errors.New("short diagnostic write")))
		}
	}
	digest := sha256.Sum256(encoded)
	o.proofDigest = hex.EncodeToString(digest[:])
	for _, check := range hard {
		put(o.hard, check)
	}
	if len(day.Drivers) == 0 {
		o.unavailable["actual daily CO2/orbital driver selection"] = true
	}
	if len(day.DynamicIce) == 0 {
		o.unavailable["exact dynamic-ice area and ice-only mass for actual thickness"] = true
	}
	if iceEvidenceUnavailable {
		o.unavailable["independently verified dynamic-ice partition and density"] = true
	}
	if len(day.SeaIceCoverPPM) == 0 && len(day.DynamicIce) == 0 {
		o.unavailable["actual open-sea dynamic ice cover fractions"] = true
	}
	for _, trace := range day.Trace {
		if !o.v2 && (trace.Emitted.HasIce || trace.Settled.Ice != (model.V2IceState{})) {
			o.unavailable["V2 cold-content/SMB/iceberg native-state adapter"] = true
		}
	}
	for _, pool := range o.config.ExtraPools {
		if !(o.v2 && isV2Pool(pool.Name)) && day.Receipt.Budget.Process["state.extra."+pool.Name+".sha256"] == "" {
			o.unavailable["native-anchored extra inventory: "+pool.Name] = true
		}
	}
	year, dayOfYear, month, date := dateOf(day.Receipt.Day)
	if dayOfYear == 1 {
		o.current.startAnchor = o.lastAnchor
	}
	values := o.values(day)
	raw := o.rawValues(day)
	width := len(values)
	prior := o.dailyRing[(dayOfYear-1)*width : dayOfYear*width]
	if year > 1 {
		o.compareDailyExact(raw, prior, dayOfYear, year)
		if exact.Complete {
			o.compareAnnualHeat(totals, dayOfYear, year)
		}
	}
	copy(prior, raw)
	for pool := range totals {
		o.heatRing[dayOfYear-1][pool] = new(big.Int).Set(totals[pool])
	}
	for index, value := range values {
		o.monthRaw[index].add(raw[index])
		o.current.rawAnnual[index].add(raw[index])
		o.annualRawMin[index] = min(o.annualRawMin[index], raw[index])
		o.annualRawMax[index] = max(o.annualRawMax[index], raw[index])
		o.monthSum[index] += value
		o.annualSum[index] += value
		o.annualMin[index] = math.Min(o.annualMin[index], value)
		o.annualMax[index] = math.Max(o.annualMax[index], value)
	}
	o.observeProcesses(day, month)
	net := new(big.Int)
	net.SetString(exact.AbsorbedSW, 10)
	out, _ := new(big.Int).SetString(exact.OutgoingLW, 10)
	net.Sub(net, out)
	o.current.netRadiation.Add(&o.current.netRadiation, net)
	if date == monthLengths[month] {
		for index, value := range values {
			o.current.rawMeans[month*width+index] = o.monthRaw[index]
			o.current.rawEnds[month*width+index] = raw[index]
			o.current.means[month*width+index] = o.monthSum[index] / float64(date)
			o.current.ends[month*width+index] = value
		}
		clear(o.monthSum)
		clear(o.monthRaw)
	}
	if dayOfYear == daysPerYear {
		o.current.endAnchor = day.Anchor
		o.finishYear()
	}
	for name, values := range day.ExtraPools {
		if prior, ok := o.initialExtra[name]; ok {
			copy(prior, values)
		}
	}
	o.lastDay, o.lastHash, o.lastAnchor, o.lastReceipt = day.Receipt.Day, day.Receipt.StateSHA256, day.Anchor, day.Receipt
	o.lastReceipt.Budget.Process = maps.Clone(day.Receipt.Budget.Process)
	return nil
}

func sameReceipt(left, right model.DayReceipt) bool {
	l, _ := json.Marshal(left)
	r, _ := json.Marshal(right)
	return string(l) == string(r)
}

func dateOf(day int) (year, dayOfYear, month, date int) {
	year, dayOfYear = (day-1)/365+1, (day-1)%365+1
	date = dayOfYear
	for date > monthLengths[month] {
		date -= monthLengths[month]
		month++
	}
	return
}

func (o *Observer) finishYear() {
	n, width := len(o.layout.Cells), len(o.annualSum)
	for index, sum := range o.annualSum {
		o.current.rawMin[index], o.current.rawMax[index] = o.annualRawMin[index], o.annualRawMax[index]
		o.current.annual[index] = sum / 365
		metricIndex := index / n
		if o.metrics[metricIndex].kind == "temperature" {
			o.current.amplitude[index] = o.annualMax[index] - o.annualMin[index]
			continue
		}
		minimum, maximum := math.Inf(1), math.Inf(-1)
		for month := 0; month < 12; month++ {
			value := o.current.means[month*width+index]
			minimum, maximum = math.Min(minimum, value), math.Max(maximum, value)
		}
		o.current.amplitude[index] = maximum - minimum
	}
	if len(o.years) > 0 {
		o.compareYearsExact(o.current, o.years[len(o.years)-1])
		o.pairs = append(o.pairs, o.currentPair)
		if len(o.pairs) > 5 {
			o.pairs[0] = pairRecord{}
			o.pairs = o.pairs[1:]
		}
	}
	o.years = append(o.years, o.current)
	if len(o.years) > 10 {
		o.years[0] = yearRecord{}
		o.years = o.years[1:]
	}
	o.startYear(o.current.year + 1)
}

func put(checks map[string]Check, check Check) {
	key := check.Name + "/" + check.Scope
	previous, found := checks[key]
	if !found || previous.Passed && !check.Passed || previous.Passed == check.Passed && (check.Relation == "at-least" && check.Value < previous.Value || check.Relation != "at-least" && check.Value > previous.Value) {
		checks[key] = check
	}
}

func sortedChecks(checks map[string]Check) []Check {
	keys := make([]string, 0, len(checks))
	for key := range checks {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]Check, 0, len(keys))
	for _, key := range keys {
		result = append(result, checks[key])
	}
	return result
}

func lastPairOnly(name string) bool {
	return strings.HasPrefix(name, "same-day-rms.") || strings.HasPrefix(name, "same-day-maximum.")
}
