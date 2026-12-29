package nextgate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"reflect"
	"sort"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/model"
)

type yearRecord struct {
	year                    int
	startAnchor, endAnchor  chronos.PrefixAnchor
	sums                    []count192
	ends, min, max          []model.WideJ
	counts                  []uint8 // at most 31 actual days in any non-leap month
	minSet                  []bool
	requests                [6][]count192
	monthlyRequests         [6][]count192
	requestDays             []uint16
	precip                  [2][]count192
	cloudCredit, extraCloud [2][]count192
	cloudSplitDays          []uint16
	assimilation            []count192
	occurred                map[string]bool
	absorbed, outgoing      big.Int
}
type pairRecord struct {
	year   int
	checks map[string]Check
}
type ackRecord struct {
	hash   string
	anchor chronos.PrefixAnchor
}
type DaySummary struct {
	Day                                                                                  int
	StateSHA256                                                                          string
	Anchor                                                                               chronos.PrefixAnchor
	Complete                                                                             bool
	WaterOpening, WaterClosing, HeatOpening, HeatClosing, CarbonOpening, CarbonClosing   string
	GrossSWJ, GrossLWJ, NetRadiationJ, WaterResidualKg, HeatResidualJ, CarbonResidualKgC string
}

type Observer struct {
	co2                      *CO2Proof
	plan                     Plan
	last                     View
	lastBefore               View
	lastDiagnosticSHA256     string
	lastReceipt              model.DayReceipt
	lastAnchor               chronos.PrefixAnchor
	verifiedHead             chronos.PrefixAnchor
	day                      int
	sealed                   bool
	acks                     []ackRecord
	unavailable              map[string]string
	hard                     map[string]Check
	window                   windowLayout
	ring                     [yearDays]*windowDay
	windowScratch            *windowDay
	current                  yearRecord
	currentPair              pairRecord
	years                    []yearRecord
	pairs                    []pairRecord
	wet                      []bool
	initialLive              []*big.Int
	probes                   map[int]*probeAccum
	probeHistory             []ProbeMonth
	summary                  DaySummary
	planSHA256               string
	physicalRegistryComplete bool
	limits                   map[string]*LimitSummary
}

func New(plan Plan, initial View, bindings Bindings) (*Observer, error) {
	n := len(plan.Grid.Cells)
	if n == 0 || n > 36*72 || plan.Grid.Rows*plan.Grid.Cols != n || plan.AionID == "" || plan.RunID == "" || plan.WorldHash == "" || plan.SourceSHA256 == "" || plan.ProgramRevision == "" || plan.PhysicsSHA256 == "" || plan.Initial.StateSHA256 == "" || plan.Initial.Day != 0 || plan.InitialAnchor.Position < 1 {
		return nil, fmt.Errorf("next gate: complete small grid and actual native birth/recipe identity required")
	}
	if len(plan.Fields) > 128 || plan.ArrayBudgetBytes <= 0 || EstimateArrayBytes(n, len(plan.Fields)) > plan.ArrayBudgetBytes {
		return nil, fmt.Errorf("next gate: bounded arrays exceed explicit host budget")
	}
	plan.Grid.Cells = append([]model.Cell(nil), plan.Grid.Cells...)
	plan.Fields = append([]Field(nil), plan.Fields...)
	plan.Carries = append([]CarrySpec(nil), plan.Carries...)
	plan.Metadata = append([]MetaSpec(nil), plan.Metadata...)
	plan.ClimatePR = append([]int32(nil), plan.ClimatePR...)
	plan.OpenSeaAreaM2 = append([]int64(nil), plan.OpenSeaAreaM2...)
	plan.AirColumns = append([]AirBinding(nil), plan.AirColumns...)
	plan.Capabilities = maps.Clone(plan.Capabilities)
	plan.WetNodes = maps.Clone(plan.WetNodes)
	retention := make(map[string][]int64, len(plan.RetentionAreaByClass))
	for class, area := range plan.RetentionAreaByClass {
		retention[class] = append([]int64(nil), area...)
	}
	plan.RetentionAreaByClass = retention
	o := &Observer{plan: plan, last: cloneView(initial), lastReceipt: copyReceipt(plan.Initial), lastAnchor: plan.InitialAnchor, unavailable: map[string]string{}, hard: map[string]Check{}, probes: map[int]*probeAccum{}}
	ids, owners, roles := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, f := range plan.Fields {
		if f.ID == "" || ids[f.ID] {
			return nil, fmt.Errorf("next gate: field identity missing/duplicate")
		}
		ids[f.ID] = true
		f.AreaM2 = append([]int64(nil), f.AreaM2...)
		if len(f.AreaM2) != n {
			f.AreaM2 = make([]int64, n)
			f.Available = false
			f.UnavailableReason = "fixed applicability support not decoded"
		}
		if f.Kind != Water && f.Kind != Carbon && f.Kind != Heat && f.Kind != Temperature {
			return nil, fmt.Errorf("next gate: unsupported field kind")
		}
		if f.Kind != Temperature {
			if f.Owner == "" || owners[f.Owner] {
				return nil, fmt.Errorf("next gate: every physical inventory has exactly one nonduplicate owner")
			}
			owners[f.Owner] = true
			if f.Alias != "" {
				return nil, fmt.Errorf("next gate: only non-inventory temperatures may alias a physical H field")
			}
			if f.Kind == Water {
				coefficient, known := phaseForRole(f.Role)
				if !known || coefficient != f.LatentJPerKg {
					return nil, fmt.Errorf("next gate: phase reference not pinned for %s", f.ID)
				}
			}
		}
		if f.Kind == Temperature {
			if f.Role == "air-temperature" && f.Available {
				if f.Alias == "" || len(plan.AirColumns) != n {
					return nil, fmt.Errorf("next gate: actual final-C H alias and bound Md/Cp columns mandatory")
				}
				derived, err := FinalAirField(f.ID, f.Alias, plan.AirColumns)
				if err != nil {
					return nil, err
				}
				f.Scale = derived.Scale
				for j, a := range derived.AreaM2 {
					if f.AreaM2[j] != a || a != plan.Grid.Cells[j].AreaM2 {
						return nil, fmt.Errorf("next gate: air column area differs")
					}
				}
			}
			if len(f.Scale) == 0 && f.Alias == "" {
				f.Scale = make([]*big.Rat, n)
				for j := range f.Scale {
					f.Scale[j] = big.NewRat(1, 1000)
				}
			}
			if len(f.Scale) != n {
				return nil, fmt.Errorf("next gate: temperature requires its actual fixed decoder")
			}
			copyScale := make([]*big.Rat, n)
			for j, s := range f.Scale {
				if s == nil || s.Sign() <= 0 {
					return nil, fmt.Errorf("next gate: invalid temperature decoder")
				}
				copyScale[j] = new(big.Rat).Set(s)
			}
			f.Scale = copyScale
		}
		for j, a := range f.AreaM2 {
			if a < 0 || a > plan.Grid.Cells[j].AreaM2 {
				return nil, fmt.Errorf("next gate: unsupported fixed area for %s", f.ID)
			}
		}
		if f.Available && f.Source == "" {
			o.missing("field-source."+f.ID, "actual projection source unspecified")
		}
		if f.Available {
			roles[f.Role] = true
		} else {
			o.missing("field."+f.ID, f.UnavailableReason)
		}
		o.plan.Fields[i] = f
	}
	for _, f := range o.plan.Fields {
		if f.Alias != "" && !ids[f.Alias] {
			o.missing("alias."+f.ID, "actual final H owner absent")
		}
	}
	for index, f := range o.plan.Fields {
		role := materialForHeatRole(f.Role)
		if role == "" || !f.Available {
			continue
		}
		partner := -1
		for j, p := range o.plan.Fields {
			if p.Kind == Water && p.Role == role && p.SupportClass == f.SupportClass && (f.MassPartner == "" || p.ID == f.MassPartner) {
				if partner >= 0 {
					return nil, fmt.Errorf("next gate: ambiguous physical heat partner")
				}
				partner = j
			}
		}
		if partner < 0 || !o.plan.Fields[partner].Available {
			o.missing("partner."+f.ID, "actual material owner unavailable for sensible/cold J")
			continue
		}
		o.plan.Fields[index].MassPartner = o.plan.Fields[partner].ID
	}
	for _, role := range requiredRoles {
		if !roles[role] {
			o.missing("role."+role, "required distinct state/temperature decoder missing; no zero substitute")
		}
	}
	for _, name := range requiredCapabilities {
		if plan.Capabilities[name] == "" {
			o.missing("capability."+name, "required source/audit/codec binding unavailable")
		}
	}
	if plan.HorizonDays < 7665 {
		o.missing("archive.horizon", "formal same-world native limit must be >=7665; a finite preflight is not the long gate")
	}
	if err := o.checkSupportClasses(); err != nil {
		return nil, err
	}
	for _, c := range plan.Carries {
		if !c.Available || c.Source == "" || c.Count < 1 {
			o.missing("carry."+c.ID, "native numerical carry decoder/recurrence unavailable")
		}
	}
	if bindings.CheckPlan == nil {
		o.missing("source.plan", "independent fixed geometry/properties/source verification missing")
	} else if err := bindings.CheckPlan(o.plan); err != nil {
		return nil, err
	}
	if bindings.CheckInitial == nil {
		o.missing("source.birth", "actual complete state codec and D0 receipt binding missing")
	} else if err := bindings.CheckInitial(initial, plan.Initial); err != nil {
		return nil, err
	}
	o.physicalRegistryComplete = bindings.CheckPlan != nil && bindings.CheckInitial != nil && plan.Capabilities["complete-native-state-codec"] != ""
	for _, role := range requiredRoles {
		if role == "air-temperature" || role == "land-temperature" || role == "fixed-ice-temperature" || role == "mixed-layer-temperature-proxy" {
			continue
		}
		o.physicalRegistryComplete = o.physicalRegistryComplete && roles[role]
	}
	for id := range o.unavailable {
		if len(id) >= 8 && (id[:8] == "support." || id[:8] == "partner." || len(id) >= 10 && id[:10] == "retention.") {
			o.physicalRegistryComplete = false
		}
	}
	if err := o.validateView(initial); err != nil {
		return nil, err
	}
	full := plan.Grid.Rows == 36 && plan.Grid.Cols == 72
	for i, c := range plan.Grid.Cells {
		if c.AreaM2 <= 0 || c.Row < 0 || c.Row >= plan.Grid.Rows || c.Col < 0 || c.Col >= plan.Grid.Cols || c.Row*plan.Grid.Cols+c.Col != i {
			return nil, fmt.Errorf("next gate: invalid ordered grid")
		}
		full = full && c.LatitudeMilliDeg == int32(-87500+5000*c.Row)
	}
	if !full {
		o.missing("domain.global-five-degree", "toy/other geometry cannot pass the fixed global gate")
	}
	o.wet = make([]bool, n)
	o.initialLive = make([]*big.Int, n)
	if len(plan.ClimatePR) != 12*n {
		o.missing("source.monthly-PR", "source-preselected wet-cell domain unavailable")
	} else {
		for cell := 0; cell < n; cell++ {
			var annual int64
			for month, length := range months {
				v := plan.ClimatePR[month*n+cell]
				if v < 0 {
					return nil, fmt.Errorf("next gate: negative source PR")
				}
				annual += int64(v) * int64(length) * 86400
			}
			o.wet[cell] = annual >= 365_000_000_000
		}
	}
	for cell := 0; cell < n; cell++ {
		v, ok := o.roleRaw(initial, "live-carbon", cell)
		if !ok {
			o.missing("birth.live-carbon", "true initial live stock unavailable")
			v = new(big.Int)
		}
		o.initialLive[cell] = v
	}
	o.window = newWindowLayout(o.plan.Fields, n)
	encoded, err := json.Marshal(o.plan)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(encoded)
	o.planSHA256 = hex.EncodeToString(digest[:])
	o.startYear(1)
	return o, nil
}

func (o *Observer) missing(id, reason string) {
	if reason == "" {
		reason = "unavailable"
	}
	if _, seen := o.unavailable[id]; !seen {
		o.unavailable[id] = reason
	}
}
func (o *Observer) hardCheck(c Check) {
	if c.Day > 0 && c.Year == 0 {
		absolute := c.Day
		year, doy, _, _ := date(absolute)
		c.Year, c.Day, c.CommittedDay = year, doy, absolute
	}
	put(o.hard, c)
}
func put(checks map[string]Check, c Check) {
	key := fmt.Sprintf("%s/%s/%d/%d", c.Name, c.Scope, c.Month, c.Band)
	old, seen := checks[key]
	if !seen || old.Passed && !c.Passed || old.Passed == c.Passed && c.Value > old.Value {
		checks[key] = c
	}
}
func copyReceipt(r model.DayReceipt) model.DayReceipt {
	r.Budget.Process = maps.Clone(r.Budget.Process)
	return r
}
func receiptHash(r model.DayReceipt) string {
	encoded, _ := json.Marshal(r)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}
func cloneView(v View) View {
	r := View{Values: map[string][]model.WideJ{}, Known: map[string][]bool{}, Carries: map[string][]Carry{}, Meta: map[string][]uint64{}}
	for id, s := range v.Values {
		r.Values[id] = append([]model.WideJ(nil), s...)
	}
	for id, s := range v.Known {
		r.Known[id] = append([]bool(nil), s...)
	}
	for id, s := range v.Carries {
		r.Carries[id] = append([]Carry(nil), s...)
	}
	for id, s := range v.Meta {
		r.Meta[id] = append([]uint64(nil), s...)
	}
	return r
}

func (o *Observer) validateView(v View) error {
	n := len(o.plan.Grid.Cells)
	for _, f := range o.plan.Fields {
		id := f.ID
		if f.Alias != "" {
			id = f.Alias
		}
		if !f.Available {
			continue
		}
		if len(v.Values[id]) != n {
			return fmt.Errorf("next gate: incomplete actual field %s", id)
		}
		if known, present := v.Known[id]; present && len(known) != n {
			return fmt.Errorf("next gate: incomplete availability mask %s", id)
		}
	}
	for _, spec := range o.plan.Carries {
		if !spec.Available {
			continue
		}
		if len(v.Carries[spec.ID]) != spec.Count {
			return fmt.Errorf("next gate: incomplete carry %s", spec.ID)
		}
		for _, value := range v.Carries[spec.ID] {
			if !canonicalCarry(spec, value) {
				return fmt.Errorf("next gate: noncanonical numerical carry %s", spec.ID)
			}
		}
	}
	for _, spec := range o.plan.Metadata {
		if spec.ID == "" || spec.Source == "" || spec.Count < 0 || len(v.Meta[spec.ID]) != spec.Count {
			return fmt.Errorf("next gate: incomplete native metadata words %s", spec.ID)
		}
	}
	return nil
}

func (o *Observer) roleRaw(v View, role string, cell int) (*big.Int, bool) {
	r := new(big.Int)
	found := false
	for _, f := range o.plan.Fields {
		if f.Role != role || f.Kind == Temperature {
			continue
		}
		w, ok := f.raw(v, cell)
		if !ok {
			return nil, false
		}
		r.Add(r, rawInteger(w))
		found = true
	}
	return r, found
}

func (o *Observer) startYear(year int) {
	n := len(o.plan.Grid.Cells)
	o.current = yearRecord{
		year: year, sums: make([]count192, 12*o.window.monthly), counts: make([]uint8, 12*o.window.monthly),
		ends: make([]model.WideJ, 12*o.window.monthEnd), min: make([]model.WideJ, o.window.extrema),
		max: make([]model.WideJ, o.window.extrema), minSet: make([]bool, o.window.extrema),
		assimilation: make([]count192, n), occurred: map[string]bool{},
	}
	for i := range o.current.requests {
		o.current.requests[i] = make([]count192, n)
	}
	for i := range o.current.precip {
		o.current.precip[i] = make([]count192, 12*n)
	}
	for i := range o.current.monthlyRequests {
		o.current.monthlyRequests[i] = make([]count192, 12*n)
	}
	o.current.requestDays = make([]uint16, 12*n)
	for i := 0; i < 2; i++ {
		o.current.cloudCredit[i] = make([]count192, 12*n)
		o.current.extraCloud[i] = make([]count192, 12*n)
	}
	o.current.cloudSplitDays = make([]uint16, 12*n)
	o.currentPair = pairRecord{year: year, checks: map[string]Check{}}
	o.probes = map[int]*probeAccum{}
}

func date(day int) (year, doy, month, dayOfMonth int) {
	year, doy = (day-1)/365+1, (day-1)%365+1
	dayOfMonth = doy
	for dayOfMonth > months[month] {
		dayOfMonth -= months[month]
		month++
	}
	return
}
func less(a, b model.WideJ) bool { return a.High < b.High || a.High == b.High && a.Low < b.Low }

func (o *Observer) Observe(day Day) error {
	diagnosticSHA, err := diagnosticHash(day)
	if err != nil {
		return err
	}
	if day.Receipt.Day == o.day && day.Anchor == o.lastAnchor && receiptHash(day.Receipt) == receiptHash(o.lastReceipt) {
		if !reflect.DeepEqual(cloneView(day.After), o.last) || !reflect.DeepEqual(cloneView(day.Before), o.lastBefore) || diagnosticSHA != o.lastDiagnosticSHA256 {
			return fmt.Errorf("next gate: repeated ACK has different physical/carry/process/constraint evidence")
		}
		if day.CheckActual != nil {
			return day.CheckActual()
		}
		return nil
	}
	if day.Receipt.Day != o.day+1 || day.Anchor.Position <= o.lastAnchor.Position {
		return fmt.Errorf("next gate: not the next actual native ACK")
	}
	if err := o.validateView(day.Before); err != nil {
		return err
	}
	if err := o.validateView(day.After); err != nil {
		return err
	}
	if !reflect.DeepEqual(cloneView(day.Before), o.last) {
		return fmt.Errorf("next gate: whole physical/carry state discontinuity")
	}
	if day.CheckActual == nil {
		o.missing("source.actual-day", "actual typed state/codec/trace/independent audit missing")
	} else if err := day.CheckActual(); err != nil {
		return err
	}
	if err := o.validateLimitDay(day); err != nil {
		return err
	}
	if err := o.observeCO2(day); err != nil {
		return err
	}
	// The same real archive may continue after a failed/stable whole-year
	// check. New ACKs invalidate only this live diagnostic seal, not the old
	// immutable report already delivered to the caller. Never restart D0.
	o.sealed = false
	o.verifiedHead = chronos.PrefixAnchor{}
	year, doy, month, dom := date(day.Receipt.Day)
	n := len(o.plan.Grid.Cells)
	if doy == 1 {
		o.current.startAnchor = o.lastAnchor
	}
	o.inspectDay(day)
	o.observeLimits(day)
	current := o.windowScratch
	if current == nil {
		current = o.window.newDay()
	}
	current.reset()
	for pool, f := range o.plan.Fields {
		s := o.window.fields[pool]
		var total count192
		complete := true
		for cell := 0; cell < n; cell++ {
			w, ok := f.raw(day.After, cell)
			if s.daily >= 0 {
				current.setCell(s.daily+cell, w, ok)
			}
			if !ok {
				complete = false
				if f.AreaM2[cell] > 0 {
					o.missing("series."+f.ID, "actual applicable daily value unavailable")
				}
				continue
			}
			if f.Kind == Heat || f.Kind == Water {
				// At most 2,592 signed 128-bit words; their exact sum fits
				// signed 192 bits without a heap integer per grid cell.
				total.add(w.High, w.Low)
			}
			zero := w == (model.WideJ{})
			valid := f.AreaM2[cell] > 0 || zero
			if f.Kind == Water || f.Kind == Carbon {
				valid = valid && w.High >= 0
			}
			if f.Kind == Heat && f.Cold {
				valid = valid && (w.High < 0 || zero)
			}
			if f.Role == "air-sensible" || f.Role == "land-sensible" || f.Role == "fixed-ice-sensible" {
				valid = valid && w.High >= 0
			}
			if f.MassPartner != "" {
				mass := day.After.Values[f.MassPartner]
				if cell >= len(mass) {
					o.missing("partner."+f.ID, "actual same-day material stock missing")
				} else {
					valid = valid && (mass[cell].High >= 0 && mass[cell] != (model.WideJ{}) || zero)
				}
			}
			o.hardCheck(Check{Name: "daily.physical-domain." + f.ID, Passed: valid, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col})
			if f.Role == "air-temperature" && f.AreaM2[cell] > 0 {
				t := normalize(rawInteger(w), f, cell)
				shown, _ := t.Float64()
				detail := "final stored H / frozen capacity; exact=" + t.RatString()
				o.hardCheck(Check{Name: "daily.final-C-air-max", Unit: "K", Value: shown, Limit: 338.15, Passed: t.Cmp(big.NewRat(33815, 100)) <= 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col, Detail: detail})
				o.hardCheck(Check{Name: "daily.final-C-air-min", Unit: "negative K for minimum ordering", Value: -shown, Limit: -173.15, Passed: t.Cmp(big.NewRat(17315, 100)) >= 0, Day: day.Receipt.Day, Row: o.plan.Grid.Cells[cell].Row, Col: o.plan.Grid.Cells[cell].Col, Detail: detail})
			}
			o.storeMonthly(s, cell, month, w)
		}
		current.addHeat(f, s, total, complete)
	}
	prior := o.ring[doy-1]
	if year > 1 {
		o.compareDaily(current, prior, doy, year)
	}
	o.ring[doy-1], o.windowScratch = current, prior
	o.current.absorbed.Add(&o.current.absorbed, rawInteger(day.AbsorbedSWJ))
	o.current.outgoing.Add(&o.current.outgoing, rawInteger(day.OutgoingLWJ))
	o.observeProcesses(day, month)
	o.observeProbes(day, month)
	if dom == months[month] {
		o.finishProbeMonth(year, month)
	}
	if doy == 365 {
		o.current.endAnchor = day.Anchor
		o.finishYear()
	}
	o.day = day.Receipt.Day
	o.lastBefore = o.last
	o.last = cloneView(day.After)
	o.lastDiagnosticSHA256 = diagnosticSHA
	o.lastReceipt = copyReceipt(day.Receipt)
	o.lastAnchor = day.Anchor
	o.acks = append(o.acks, ackRecord{receiptHash(day.Receipt), day.Anchor})
	return nil
}

func diagnosticHash(day Day) (string, error) {
	// Physical before/after/carries are compared separately to their one-day
	// retained values. Hash only compact process/probe/constraint evidence,
	// not an additional full-state JSON/frame or the executable callback.
	payload := struct {
		Audit                                             model.Budget
		SW, LW, Assim, Auto, Det, ExternalIn, ExternalOut model.WideJ
		Process                                           *ProcessDay
		Probes                                            []ProbeSample
		Limits                                            *LimitDay
		PlantD1                                           []flora.CO2DayInput
	}{day.Audit, day.AbsorbedSWJ, day.OutgoingLWJ, day.AssimilationKgC, day.AutotrophicRespirationKgC, day.DetritusRespirationKgC, day.ExternalWaterInKg, day.ExternalWaterOutKg, day.Process, day.Probes, day.Limits, day.CO2}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func (o *Observer) inspectDay(day Day) {
	n := len(o.plan.Grid.Cells)
	before, after := inventories(o.plan.Fields, day.Before, n), inventories(o.plan.Fields, day.After, n)
	o.hardCheck(Check{Name: "daily.independent-audit-native-budget-binding", Passed: sameBudget(day.Audit, day.Receipt.Budget), Day: day.Receipt.Day})
	o.hardCheck(Check{Name: "daily.no-external-water", Passed: day.ExternalWaterInKg == (model.WideJ{}) && day.ExternalWaterOutKg == (model.WideJ{}), Day: day.Receipt.Day})
	sw, lw := rawInteger(day.AbsorbedSWJ), rawInteger(day.OutgoingLWJ)
	net := new(big.Int).Sub(sw, lw)
	assim, respA, respD := rawInteger(day.AssimilationKgC), rawInteger(day.AutotrophicRespirationKgC), rawInteger(day.DetritusRespirationKgC)
	carbonNet := new(big.Int).Sub(new(big.Int).Sub(assim, respA), respD)
	process := day.Receipt.Budget.Process
	o.hardCheck(Check{Name: "daily.gross-process-and-no-external-binding", Passed: process["heat.absorbed_radiation_j"] == sw.String() && process["heat.outgoing_radiation_j"] == lw.String() && process["flora.assimilation_kg_c"] == assim.String() && process["flora.respiration_kg_c"] == new(big.Int).Add(respA, respD).String() && process["water.external_in_kg"] == "0" && process["water.external_out_kg"] == "0", Day: day.Receipt.Day})
	o.hardCheck(Check{Name: "daily.gross-boundary-domain", Passed: sw.Sign() >= 0 && lw.Sign() >= 0 && assim.Sign() >= 0 && respA.Sign() >= 0 && respD.Sign() >= 0, Day: day.Receipt.Day})
	o.summary = DaySummary{Day: day.Receipt.Day, StateSHA256: day.Receipt.StateSHA256, Anchor: day.Anchor, Complete: o.physicalRegistryComplete && day.CheckActual != nil && before.Complete && after.Complete, GrossSWJ: sw.String(), GrossLWJ: lw.String(), NetRadiationJ: net.String()}
	if !o.summary.Complete {
		o.missing("inventory.complete", "all distinct physical owners plus actual source/codec binding required; partial sums are not the world's inventory")
		return
	}
	o.summary.WaterOpening, o.summary.WaterClosing = before.Water.String(), after.Water.String()
	o.summary.HeatOpening, o.summary.HeatClosing = before.Heat.String(), after.Heat.String()
	o.summary.CarbonOpening, o.summary.CarbonClosing = before.Carbon.String(), after.Carbon.String()
	o.summary.WaterResidualKg = new(big.Int).Sub(after.Water, before.Water).String()
	o.summary.HeatResidualJ = new(big.Int).Sub(new(big.Int).Sub(after.Heat, before.Heat), net).String()
	o.summary.CarbonResidualKgC = new(big.Int).Sub(new(big.Int).Sub(after.Carbon, before.Carbon), carbonNet).String()
	o.hardCheck(Check{Name: "daily.exact-water-and-main-ledger", Passed: ledgerMatches(day.Receipt.Budget.Water, before.Water, after.Water, new(big.Int)), Day: day.Receipt.Day})
	o.hardCheck(Check{Name: "daily.exact-heat-and-main-ledger", Passed: ledgerMatches(day.Receipt.Budget.Heat, before.Heat, after.Heat, net), Day: day.Receipt.Day, Detail: "gross SW/LW checked separately; main In/Out is canonical net, never gross counted twice"})
	o.hardCheck(Check{Name: "daily.exact-carbon-and-main-ledger", Passed: ledgerMatches(day.Receipt.Budget.Flora, before.Carbon, after.Carbon, carbonNet), Day: day.Receipt.Day})
}

func (o *Observer) Latest() DaySummary { return o.summary }

// HardFailure returns the first already-observed daily violation. Historical
// trend comparisons are reported separately and never stop an unrelated day.
func (o *Observer) HardFailure() (Check, bool) {
	var first Check
	for _, check := range o.hard {
		if check.Passed {
			continue
		}
		if first.Name == "" || check.CommittedDay < first.CommittedDay ||
			check.CommittedDay == first.CommittedDay && check.Name < first.Name {
			first = check
		}
	}
	return first, first.Name != ""
}

// EstimateArrayBytes is the original dense-layout admission formula. Retain
// that contract for existing plans; the actual layout retains only the
// columns consumed by rolling checks. Neither figure is a peak-RSS bound.
func EstimateArrayBytes(cells, fields int) int64 {
	return int64(cells)*int64(fields)*(365*17+10*(12*(24+16+2)+32+1)) + int64(cells)*10*(6*24+24*24+24+48*24+72*24+24*2)
}

func (o *Observer) Seal(verified Sequence) error {
	if string(verified.AionID) != o.plan.AionID || string(verified.RunID) != o.plan.RunID || string(verified.WorldHash) != o.plan.WorldHash || receiptHash(verified.Initial) != receiptHash(o.plan.Initial) || len(verified.Days) != o.day || len(verified.Cuts) != o.day+1 || verified.Cuts[0] != o.plan.InitialAnchor {
		return fmt.Errorf("next gate: full native identity/birth/ACK count differs")
	}
	for i, receipt := range verified.Days {
		if receipt.Day != i+1 || receiptHash(receipt) != o.acks[i].hash || verified.Cuts[i+1] != o.acks[i].anchor {
			return fmt.Errorf("next gate: native receipt/cut differs at day %d", i+1)
		}
	}
	if verified.Head.Position < o.lastAnchor.Position {
		return fmt.Errorf("next gate: verified head precedes observed ACK")
	}
	o.sealed = true
	o.verifiedHead = verified.Head
	return nil
}

func sorted(m map[string]Check) []Check {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	r := make([]Check, 0, len(keys))
	for _, k := range keys {
		r = append(r, m[k])
	}
	return r
}
