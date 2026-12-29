package earth

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strconv"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	nextgate "github.com/origin-realm/origin/world/earth/stability/next"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type v3StableWindow struct {
	observer *nextgate.Observer
	history  native.History
	before   nextgate.View
	pending  nextgate.Day
}

func (s *v3FalloutClock) newV3StableWindow(history native.History) (*v3StableWindow, error) {
	if len(history.Days) != 0 || len(history.Cuts) != 1 || history.Head != history.Cuts[0] {
		return nil, fmt.Errorf("no complete D0 rolling window may be inferred from an existing suffix")
	}
	m := s.stable.mapper
	temperatures, err := m.temperatures(s.initial.Core)
	if err != nil {
		return nil, err
	}
	guard, err := m.SharedGuard(s.initial, temperatures, history.Initial, history.Head, hashV3FalloutState, nil)
	if err != nil {
		return nil, err
	}
	initial, err := m.Project(s.initial, temperatures)
	if err != nil {
		return nil, err
	}
	materials := s.core.materials
	pr := make([]int32, 12*len(m.grid.Cells))
	for month := range 12 {
		for cell := range m.grid.Cells {
			pr[month*len(m.grid.Cells)+cell] = materials.input.At(cell, month).PR
		}
	}
	plan := m.Plan(nextgate.Plan{AionID: history.AionID, WorldHash: string(history.WorldHash), RunID: string(history.RunID),
		SourceSHA256: materials.identity.InputSHA256, PhysicsSHA256: s.parameterSHA, ProgramRevision: s.stable.profile.OperatorRevision,
		Initial: history.Initial, InitialAnchor: history.Head, ClimatePR: pr, PureIceDensityBits: math.Float64bits(917),
		ArrayBudgetBytes: 2_200_000_000, HorizonDays: s.core.parameters.LimitDays,
		Capabilities: map[string]string{
			"complete-native-state-codec":            s.parameterSHA,
			"all-numerical-carries":                  s.parameterSHA,
			"independent-per-pool-daily-audit":       s.parameterSHA,
			"actual-source-forcing-and-face-audit":   s.parameterSHA,
			"fixed-physical-supports":                materials.identity.InputSHA256,
			"final-C-air-H-and-bound-capacity":       m.columnsSHA,
			"pure-salt-ice-mass-and-actual-area":     "modelled wet support, 900 kg/m² optical area, 917 kg/m³ mass density; unknown-water separately labelled",
			"actual-process-and-demand-trace":        "ComputeFull: exact same-cut native audit and receipts",
			"physiological-CO2-witness":              nextgate.CO2Recipe,
			"compact-constraint-day-source":          "actual post-cloud thermal window",
			"fixed-nonleap-365-day-forcing-calendar": "INM Jan-Dec, calendarFor",
		}})
	if s.stable.profile.drainage() {
		plan.Capabilities["physiological-CO2-controls"] = nextgate.CO2ControlsRecipe
	}
	observer, err := nextgate.New(plan, initial, nextgate.Bindings{
		CheckPlan: func(p nextgate.Plan) error {
			if p.PhysicsSHA256 != s.parameterSHA || p.ProgramRevision != s.stable.profile.OperatorRevision ||
				p.SourceSHA256 != materials.identity.InputSHA256 || p.Grid.Rows != m.grid.Rows || p.Grid.Cols != m.grid.Cols {
				return fmt.Errorf("C-stable observation source or physics changed")
			}
			return nil // m verified cell-by-cell source supports and exact final-air capacity.
		},
		CheckInitial: func(v nextgate.View, birth model.DayReceipt) error {
			mapped, err := m.mappedQuantity(v)
			if err != nil || mapped != guard.Original || !reflect.DeepEqual(birth, history.Initial) {
				return fmt.Errorf("C-stable mapped birth differs from committed D0")
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if gaps := observer.InstallationGaps(); len(gaps) != 0 {
		return nil, fmt.Errorf("C-stable observation independent source binding incomplete: %v", gaps)
	}
	return &v3StableWindow{observer: observer, history: history, before: initial}, nil
}

func (s *v3FalloutClock) stageV3StableWindow(w *v3StableWindow, result cloudfallout.DayResult, receipt model.DayReceipt) error {
	m := s.stable.mapper
	after, err := m.Project(result.State, result.Trace.FinalTemperature)
	if err != nil {
		return err
	}
	process, err := v3StableProcessDay(s.current, result, m.wet, m.grid)
	if err != nil {
		return err
	}
	day := nextgate.Day{Receipt: v3StableCopyReceipt(receipt), Before: w.before, After: after, Audit: result.Budget,
		Process: process}
	if receipt.Day == 1 {
		day.CO2, err = s.captureV3StablePlants(result)
		if err != nil {
			return err
		}
	}
	for _, q := range []struct {
		key string
		out *model.WideJ
	}{{"heat.absorbed_radiation_j", &day.AbsorbedSWJ}, {"heat.outgoing_radiation_j", &day.OutgoingLWJ},
		{"water.external_in_kg", &day.ExternalWaterInKg}, {"water.external_out_kg", &day.ExternalWaterOutKg}} {
		i, ok := new(big.Int).SetString(result.Budget.Process[q.key], 10)
		if !ok || i.Sign() < 0 {
			return fmt.Errorf("C-stable observation has no actual audited %s", q.key)
		}
		if *q.out, err = model.WideJFromBig(i); err != nil {
			return err
		}
	}
	var carbon [3]big.Int
	for i := range process.Assimilation {
		carbon[0].Add(&carbon[0], big.NewInt(process.Assimilation[i]))
		carbon[1].Add(&carbon[1], big.NewInt(process.AutotrophicRespiration[i]))
		carbon[2].Add(&carbon[2], big.NewInt(process.DetritusRespiration[i]))
	}
	for i, out := range []*model.WideJ{&day.AssimilationKgC, &day.AutotrophicRespirationKgC, &day.DetritusRespirationKgC} {
		if *out, err = model.WideJFromBig(&carbon[i]); err != nil {
			return err
		}
	}
	w.pending = day
	return nil
}

// The actual StepV2 call is in physical_finalize, before post-cloud air
// adjustment. Preserve its soil, land temperature and incident SW, not the
// seven display columns. Re-evaluation is diagnostic and cannot fund growth.
func (s *v3FalloutClock) captureV3StablePlants(result cloudfallout.DayResult) ([]flora.CO2DayInput, error) {
	grid := s.core.materials.input.Grid
	t := result.Trace
	p, d := t.Core.Prepared, t.Core.FinalDry
	n := len(grid.Cells)
	for _, size := range []int{len(t.Drivers), len(s.current.Core.Dry), len(p.Dry), len(p.Surface), len(d.Cells), len(d.Temperature), len(d.Flora), len(d.Condensation), len(t.CoreState.Dry), len(result.State.Core.Dry)} {
		if size != n || n != grid.Rows*grid.Cols {
			return nil, fmt.Errorf("stable D1 CO2: incomplete actual plant trace")
		}
	}
	cells := make([]flora.CO2DayInput, n)
	for i, c := range grid.Cells {
		final, end := d.Cells[i], result.State.Core.Dry[i]
		if t.Drivers[i].DayOfYear != 1 || p.Dry[i].Flora != s.current.Core.Dry[i].Flora || final.Flora != end.Flora || d.Flora[i].State != final.Flora ||
			final.VaporKg != d.Condensation[i].RemainingVaporKg || final.VaporKg != t.CoreState.Dry[i].VaporKg ||
			final.Water.SoilLiquidKg != end.Water.SoilLiquidKg || final.Water.Snow != end.Water.Snow || t.CoreState.Dry[i].Water != end.Water {
			return nil, fmt.Errorf("stable D1 CO2: cell %d did not bind the actual carbon, water and clock", i)
		}
		cells[i] = flora.CO2DayInput{Cell: c, Temperature: d.Temperature[i], SurfaceSWMilliWPerM2: p.Surface[i].Dry.SurfaceSWMilliW,
			Water:  model.WaterDay{State: model.WaterState{VaporKg: final.VaporKg, LandLiquidKg: final.Water.SoilLiquidKg, SnowKg: final.Water.Snow.Kg}, LandCapacityKg: c.BareLandAreaM2() * 150},
			Before: p.Dry[i].Flora, Observed: d.Flora[i], CO2MilliPPM: t.Drivers[i].CO2MilliPPM}
	}
	return cells, nil
}

// Bind the complete witness to the ordinary native receipt before ACK. The
// counterfactual cannot write a plant state, transfer or post-native budget.
func (s *v3FalloutClock) bindV3StableCO2Receipt(result cloudfallout.DayResult, receipt model.DayReceipt) error {
	m := s.stable.mapper
	beforeTemp, err := m.temperatures(s.current.Core)
	if err != nil {
		return err
	}
	before, err := m.Project(s.current, beforeTemp)
	if err != nil {
		return err
	}
	after, err := m.Project(result.State, result.Trace.FinalTemperature)
	if err != nil {
		return err
	}
	process, err := v3StableProcessDay(s.current, result, m.wet, m.grid)
	if err != nil {
		return err
	}
	plants, err := s.captureV3StablePlants(result)
	if err != nil {
		return err
	}
	proof, err := nextgate.BuildCO2Proof(s.genesis, m.grid, nextgate.Day{
		Receipt: receipt, Before: before, After: after, Process: process, CO2: plants,
	}, true)
	if err != nil {
		return err
	}
	digest, err := proof.NativeDigest()
	if err != nil {
		return err
	}
	receipt.Budget.Process[nextgate.CO2NativeProofKey] = digest
	return nil
}

func (w *v3StableWindow) commit(receipt model.DayReceipt, anchor chronos.PrefixAnchor, limits V3FalloutLimitsDay) error {
	day := w.pending
	w.pending = nextgate.Day{}
	if receipt.Day != len(w.history.Days)+1 || !v3StableSameReceipt(day.Receipt, receipt) || !v3StableSameBudget(day.Audit, receipt.Budget) {
		return fmt.Errorf("C-stable physical and independent gross audit came from another candidate")
	}
	day.Anchor, day.Receipt = anchor, receipt
	day.Limits = v3StableWindowLimits(limits)
	day.CheckActual = func() error {
		// The only stage caller is the result of ComputeFull with the bound
		// independent source, receiver, heat, carry and stock verifier. That actual
		// receipt was compared in full above with both candidate and native ACK.
		if !v3StableSameBudget(day.Audit, day.Receipt.Budget) || !v3StableSameReceipt(receipt, day.Receipt) {
			return fmt.Errorf("C-stable audited candidate differs from committed native state")
		}
		return nil
	}
	if err := w.observer.Observe(day); err != nil {
		return err
	}
	if failed, ok := w.observer.HardFailure(); ok {
		return fmt.Errorf("same-ACK physical observation %s at row %d col %d does not close: %s", failed.Name, failed.Row, failed.Col, failed.Detail)
	}
	w.before = day.After
	w.history.Days = append(w.history.Days, v3StableCopyReceipt(receipt))
	w.history.Cuts = append(w.history.Cuts, anchor)
	w.history.Head = anchor
	return nil
}

func v3StableProcessDay(before cloudfallout.State, result cloudfallout.DayResult, wet []wetstep.Support, grid model.Grid) (*nextgate.ProcessDay, error) {
	t := result.Trace
	core := t.Core
	n := len(grid.Cells)
	if len(before.Core.Dry) != n || len(core.Prepared.Dry) != n || len(t.OriginalSeam.Requests) != n ||
		len(core.FinalDry.Condensation) != n || len(core.FinalDry.Flora) != n || len(result.State.Core.Wet.Nodes) != len(wet) {
		return nil, fmt.Errorf("C-stable incomplete audited same-day process shapes")
	}
	p := &nextgate.ProcessDay{Occurred: map[string]bool{}, TropicalCoveredM2: make([]*big.Rat, n), TropicalCoverKnown: make([]bool, n)}
	for i := range p.ClimateRequested {
		p.ClimateRequested[i], p.ClimatePaid[i] = make([]int64, n), make([]int64, n)
	}
	for _, x := range []*[]int64{&p.ExtraCloudRain, &p.ExtraCloudSnow, &p.CloudRainCredit, &p.CloudSnowCredit,
		&p.Assimilation, &p.AutotrophicRespiration, &p.DetritusRespiration, &p.Turnover} {
		*x = make([]int64, n)
	}
	for cell := range grid.Cells {
		r := t.OriginalSeam.Requests[cell]
		p.ClimateRequested[0][cell], p.ClimateRequested[1][cell], p.ClimateRequested[2][cell] = r.Requested.RainKg, r.Requested.SnowKg, max(0, r.SignedEvapKg)
		paid := core.FinalDry.Condensation[cell].Paid
		p.ClimatePaid[0][cell], p.ClimatePaid[1][cell] = paid.RainKg, paid.SnowKg
		p.ClimatePaid[2][cell] = core.Prepared.Dry[cell].VaporKg - before.Core.Dry[cell].VaporKg
		fc := core.FinalDry.Flora[cell].Flux
		p.Assimilation[cell], p.Turnover[cell] = fc.AssimilationKgC, fc.TurnoverKgC
		p.AutotrophicRespiration[cell], p.DetritusRespiration[cell] = fc.AutotrophicRespirationKgC, fc.DetritusRespirationKgC
		p.Occurred["carbon-assimilation"] = p.Occurred["carbon-assimilation"] || fc.AssimilationKgC > 0
		p.Occurred["carbon-turnover"] = p.Occurred["carbon-turnover"] || fc.TurnoverKgC > 0
		p.Occurred["carbon-respiration"] = p.Occurred["carbon-respiration"] || fc.RespirationKgC > 0
	}
	for _, site := range t.SitePayments {
		if site.Cell < 0 || site.Cell >= n {
			return nil, fmt.Errorf("C-stable independently audited source receipt missing its real cell")
		}
		i := site.Cell
		p.CloudRainCredit[i] += site.CloudRainCreditKg
		p.CloudSnowCredit[i] += site.CloudSnowCreditKg
		p.ExtraCloudRain[i] += site.ExtraLiquidKg
		p.ExtraCloudSnow[i] += site.ExtraIceKg
	}
	for cell := range grid.Cells {
		p.ClimatePaid[0][cell] += p.CloudRainCredit[cell]
		p.ClimatePaid[1][cell] += p.CloudSnowCredit[cell]
		p.Occurred["rain"] = p.Occurred["rain"] || p.ClimatePaid[0][cell] > 0 || p.ExtraCloudRain[cell] > 0
		p.Occurred["snow"] = p.Occurred["snow"] || p.ClimatePaid[1][cell] > 0 || p.ExtraCloudSnow[cell] > 0
		p.Occurred["evaporation"] = p.Occurred["evaporation"] || p.ClimatePaid[2][cell] > 0
	}
	for _, face := range core.Air.Faces {
		p.Occurred["air-heat-transport"] = p.Occurred["air-heat-transport"] || face.DryAirJ != (model.WideJ{})
		p.Occurred["vapor-transport"] = p.Occurred["vapor-transport"] || face.VaporKg != 0
	}
	for _, post := range t.Receivers.FinalWet.Postings {
		if !post.Accepted {
			continue
		}
		switch post.Posting.Kind {
		case wetstep.Runoff:
			p.Occurred["runoff"] = true
		case wetstep.ShelfDrain, wetstep.CalvedIceberg:
			p.Occurred["fixed-snow-to-sea"] = true
		case wetstep.PaidPhase:
			p.Occurred["sea-ice-growth"] = p.Occurred["sea-ice-growth"] || post.IceKg > 0
			p.Occurred["sea-ice-melt"] = p.Occurred["sea-ice-melt"] || post.IceKg < 0
		}
	}
	for _, phase := range t.Receivers.FinalWet.Phases {
		p.Occurred["sea-ice-growth"] = p.Occurred["sea-ice-growth"] || phase.FrozenKg > 0
		p.Occurred["sea-ice-melt"] = p.Occurred["sea-ice-melt"] || phase.MeltedKg > 0
	}
	for _, face := range t.Receivers.FinalWet.HeatFaces {
		p.Occurred["sea-heat-transport"] = p.Occurred["sea-heat-transport"] || face.J != (model.WideJ{})
	}
	for node, support := range wet {
		kg := result.State.Core.Wet.Nodes[node].Column.IceKg
		// Optical area is this model's exact mass coverage law, not an
		// observed ice chart or evidence of known salinity in UnknownClosed.
		numerator := min(kg, 900*support.AreaM2)
		p.IcePieces = append(p.IcePieces, nextgate.IcePiece{NodeID: strconv.Itoa(node), Cell: support.Cell, IceKg: kg,
			AreaNumerator: strconv.FormatInt(numerator, 10), AreaDenominator: "900", Available: true})
		if support.Class == wetstep.CertifiedOpen {
			if p.TropicalCoveredM2[support.Cell] == nil {
				p.TropicalCoveredM2[support.Cell] = new(big.Rat)
			}
			p.TropicalCoveredM2[support.Cell].Add(p.TropicalCoveredM2[support.Cell], big.NewRat(numerator, 900))
			p.TropicalCoverKnown[support.Cell] = true
		}
	}
	return p, nil
}

func v3StableWindowLimits(l V3FalloutLimitsDay) *nextgate.LimitDay {
	point := func(p *v3FalloutLimitPoint) *nextgate.LimitPoint {
		if p == nil {
			return nil
		}
		q := p.ActualPhase
		return &nextgate.LimitPoint{Cell: p.Cell, AreaM2: p.AreaM2, UnresolvedKg: p.UnresolvedKg, VaporKg: p.VaporKg,
			CapacityKg: p.CapacityKg, Cause: p.Cause, WindowAvailable: p.WindowAvailable, WindowWitnessReason: p.WindowWitnessReason,
			RemainingWarmingJ: p.RemainingWarmingJ, RemainingCoolingJ: p.RemainingCoolingJ, BeforeAir: p.BeforeAir, FinalAir: p.FinalAir,
			LowerAirH: p.LowerAir, UpperAirH: p.UpperAir,
			ActualPhase: nextgate.LimitPhase{CondensedLiquidKg: q.CondensedLiquidKg, DepositedIceKg: q.DepositedIceKg,
				ReEvaporatedLiquidKg: q.ReEvaporatedLiquidKg, SublimatedIceKg: q.SublimatedIceKg, SensibleDelta: q.SensibleDelta}}
	}
	category := func(c v3FalloutLimitsCategory) nextgate.LimitCategory {
		return nextgate.LimitCategory{Count: c.Count, First: point(c.First), Peak: point(c.Peak)}
	}
	return &nextgate.LimitDay{Day: l.Day, StateSHA256: l.StateSHA256, Anchor: l.Anchor, Cells: l.Cells,
		Excess: category(l.Excess), ReEvap: category(l.ReEvap), NoCapacity: category(l.NoCapacity), NoWindow: category(l.NoWindow)}
}
