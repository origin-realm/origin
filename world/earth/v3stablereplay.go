package earth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

// Only read from a sealed day. The digest covers the day receipts and
// physical diagnostics, not host time, film paths or one-off stop guards.
// The numerator is per band, south to north. Sum numerator and area before
// dividing to obtain a global temperature, never average the 36 row means.
type V3StableProof struct {
	Schema   string     `json:"schema"`
	DailySHA string     `json:"daily_chain_sha256"`
	FirstDay int        `json:"current_year_first_day"`
	Through  int        `json:"through"`
	NetJ     string     `json:"current_year_net_j"`
	AreaM2   [36]int64  `json:"band_area_m2"`
	Air      [36]string `json:"sum_air_mk_m2_day"`
}

// Private replay and live ACKs use the same projection, including the
// in-progress month. No climate decision is based on the film or stderr.
type v3StableFeed struct {
	s           *v3FalloutClock
	until       int
	window      *v3StableWindow
	vegetation  v3StableVegetation
	delivery    v3DeliveryToDate
	chain       [sha256.Size]byte
	area        [36]int64
	air         [36]big.Int
	yearOpening big.Int

	// One pending candidate, captured while s.current is still the donor.
	limits V3FalloutLimitsDay
	flora  []v3StableFloraPoint
	temp   []model.Temperatures
	err    error
}

func (f *v3StableFeed) open(h native.History) error {
	if f.window != nil || len(h.Cuts) != len(h.Days)+1 {
		return fmt.Errorf("earth stable: cannot begin diagnostics without the exact birth cut")
	}
	// Start from the real D0, not the last state in the proposed prefix.
	h.Days = nil
	h.Cuts = []chronos.PrefixAnchor{h.Cuts[0]}
	h.Head = h.Cuts[0]
	w, err := f.s.newV3StableWindow(h)
	if err != nil {
		return fmt.Errorf("earth stable: cannot initialize from the native D0: %w", err)
	}
	f.window = w
	for _, c := range f.s.core.materials.input.Grid.Cells {
		if c.Row < 0 || c.Row >= len(f.area) || c.AreaM2 <= 0 {
			return fmt.Errorf("earth stable: no g0 band for this opening")
		}
		f.area[c.Row] += c.AreaM2
	}
	return nil
}

func (f *v3StableFeed) stage(result cloudfallout.DayResult, r model.DayReceipt) {
	s := f.s
	m := s.core.materials
	grid := m.input.Grid
	f.err = nil
	f.limits, f.err = captureV3FalloutLimits(grid, result, r)
	if f.err != nil {
		return
	}
	l := &f.limits
	l.WorldHash, l.RunID = string(f.window.history.WorldHash), string(f.window.history.RunID)
	l.InputSHA, l.PhysicsSHA = m.identity.InputSHA256, s.parameterSHA
	l.Weather, f.err = captureV3FalloutWeather(grid, s.current, result, r.Day)
	if f.err != nil {
		l.WeatherUnavailable = f.err.Error()
	}
	stable, err := s.stable.observe(result, s.binding.WetSupports)
	if err == nil && s.stable.drainage != nil {
		stable.RunoffClasses, err = s.stable.drainage.observe(s.current.Core, result.State.Core, result.Trace.Core, s.binding.WetSupports)
	}
	if err == nil && s.stable.delivery != nil {
		proof := s.stable.deliveryDay
		if proof == nil || proof.Day != r.Day || proof.ClosingStateSHA256 != r.StateSHA256 || r.Budget.Process[v3DeliveryNativeKey] == "" {
			err = fmt.Errorf("runoff delivery: missing native D%d commitment", r.Day)
		} else {
			stable.RunoffDelivery = &v3DeliveryObservation{DayProof: proof}
		}
	}
	if err == nil {
		stable.Gross, err = stableGrossFlows(s.current.Core, result, s.binding.IceSupports)
	}
	if err == nil && !s.stable.profile.drainage() {
		stable.Polar, err = observeV3Poles(grid, result.Trace, r)
	}
	if err == nil {
		err = s.stageV3StableWindow(f.window, result, r)
	}
	f.err = err
	if err != nil {
		l.StableUnavailable = err.Error()
		return
	}
	l.Stable = &stable
	f.flora = captureV3StableFlora(grid, s.current, result)
	f.temp = append(f.temp[:0], result.Trace.FinalTemperature...)
}

// commit is private for old prefix cuts until native confirms the entire
// plan. The writer invokes it only after its real durable ACK.
func (f *v3StableFeed) commit(r model.DayReceipt, a chronos.PrefixAnchor, publish bool) (V3FalloutLimitsDay, error) {
	l := f.limits
	f.limits = V3FalloutLimitsDay{}
	l.Anchor = a
	if f.err != nil {
		return l, f.err
	}
	if l.Day != r.Day || l.StateSHA256 != r.StateSHA256 || l.Stable == nil || !v3StableSameReceipt(f.window.pending.Receipt, r) {
		return l, fmt.Errorf("stable observation or inventory belongs to another native candidate")
	}
	l.Stable.BareLandMonth = f.vegetation.commit(r.Day, f.flora)
	if r.Day <= 3 || r.Day == f.until || atV3StableMonthEnd(r.Day) {
		g, err := f.s.stable.mapper.SharedGuard(f.s.current, f.temp, r, a, hashV3FalloutState, nil)
		if err != nil {
			return l, err
		}
		l.Stable.Inventory = &g
	}
	if err := f.window.commit(r, a, l); err != nil {
		return l, err
	}
	if r.Day == 1 && f.s.stable.profile.drainage() {
		l.Stable.PlantCO2 = f.window.observer.Report().PlantCO2
	}
	if delivery := l.Stable.RunoffDelivery; delivery != nil {
		var err error
		delivery.ToDate, err = f.delivery.append(delivery.DayProof)
		if err != nil {
			return l, err
		}
	}
	if err := f.accumulate(r, l); err != nil {
		return l, err
	}
	if publish && (r.Day%365 == 0 || r.Day == f.until) {
		if err := f.window.observer.Seal(f.window.history); err != nil {
			return l, err
		}
		if err := f.sealedReport(&l, r); err != nil {
			return l, err
		}
	}
	return l, nil
}

func (f *v3StableFeed) accumulate(r model.DayReceipt, l V3FalloutLimitsDay) error {
	if (r.Day-1)%365 == 0 {
		for i := range f.air {
			f.air[i].SetInt64(0)
		}
		if _, ok := f.yearOpening.SetString(r.Budget.Heat.Opening, 10); !ok {
			return fmt.Errorf("stable proof: invalid heat opening D%d", r.Day)
		}
	}
	var z, area big.Int
	for i, c := range f.s.core.materials.input.Grid.Cells {
		z.Mul(z.SetInt64(int64(f.temp[i].AirMK)), area.SetInt64(c.AreaM2))
		f.air[c.Row].Add(&f.air[c.Row], &z)
	}
	st := *l.Stable
	st.CandidateWallMicros = 0
	if r.Day > 3 && !atV3StableMonthEnd(r.Day) {
		st.Inventory = nil
	}
	l.Stable = &st
	body, err := json.Marshal(struct {
		Receipt     model.DayReceipt
		Observation V3FalloutLimitsDay
	}{r, l})
	if err != nil {
		return err
	}
	h := sha256.New()
	h.Write(f.chain[:])
	h.Write(body)
	h.Sum(f.chain[:0])
	return nil
}

func (f *v3StableFeed) sealedReport(l *V3FalloutLimitsDay, r model.DayReceipt) error {
	gate := f.window.observer.Report()
	if !gate.Sealed || gate.FinalAnchor != l.Anchor || gate.NativeHead != l.Anchor || gate.Days != r.Day || gate.CutoffStateSHA256 != r.StateSHA256 {
		return fmt.Errorf("stable proof: missing the exact verified D%d cut", r.Day)
	}
	h, ok := new(big.Int).SetString(r.Budget.Heat.Closing, 10)
	if !ok {
		return fmt.Errorf("stable proof: invalid heat closing D%d", r.Day)
	}
	proof := V3StableProof{Schema: "origin.earth.stable-cut/1", Through: r.Day, FirstDay: r.Day - (r.Day-1)%365,
		AreaM2: f.area, DailySHA: hex.EncodeToString(f.chain[:]), NetJ: h.Sub(h, &f.yearOpening).String()}
	for i := range f.air {
		proof.Air[i] = f.air[i].String()
	}
	l.StabilityProof = &proof
	l.StabilityYear = &gate
	return nil
}

// DiagnoseV3Stable cold-replays one closed world using only its bound
// inputs and the two native journals. Never open a writer, film or day log.
func (r Runner) DiagnoseV3Stable() (V3FalloutLimitsDay, error) {
	s, out, err := r.openV3Stable()
	if err != nil {
		return V3FalloutLimitsDay{}, err
	}
	f := v3StableFeed{s: s}
	s.observe = f.stage
	defer func() { s.observe = nil }()
	var last V3FalloutLimitsDay
	h, err := s.native(out).VerifyDiagnostics(native.ReplayDiagnostics{
		Open: func(plan native.History) error {
			f.until = len(plan.Days)
			if f.until == 0 {
				return fmt.Errorf("stable diagnosis: no committed day; advance at least D1 first")
			}
			return f.open(plan)
		},
		Day: func(d model.DayReceipt, a chronos.PrefixAnchor) error {
			var err error
			last, err = f.commit(d, a, false)
			return err
		},
	})
	if err != nil {
		return V3FalloutLimitsDay{}, err
	}
	if err := f.window.observer.Seal(h); err != nil {
		return V3FalloutLimitsDay{}, err
	}
	if err := f.sealedReport(&last, h.Days[len(h.Days)-1]); err != nil {
		return V3FalloutLimitsDay{}, err
	}
	last.Stable.CandidateWallMicros = 0
	return last, nil
}

func (f *v3StableFeed) restore(ctx context.Context) *native.ReplayDiagnostics {
	return &native.ReplayDiagnostics{
		Open: f.open,
		Day: func(d model.DayReceipt, a chronos.PrefixAnchor) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			_, err := f.commit(d, a, false)
			return err
		},
	}
}
