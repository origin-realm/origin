package earth

import (
	"encoding/json"
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// RecordV3ClockSeaLedger replays the native books read-only. The output only
// becomes visible at its final path after every physical receipt and ACK agrees.
// It is not a new Earth journal and cannot be used to continue a run.
func (r Runner) RecordV3ClockSeaLedger(path string) (V3ClockRun, error) {
	recorder := &v3SeaLedger{path: path}
	defer func() { recorder.v3ClockEvidenceFile.close() }()
	result, err := r.replayV3Clock(recorder)
	if err != nil {
		return V3ClockRun{}, err
	}
	if err := recorder.publish(); err != nil {
		return V3ClockRun{}, err
	}
	return result, nil
}

type v3SeaLedger struct {
	*v3ClockEvidenceFile
	path    string
	json    *json.Encoder
	clock   *v3FalloutClock
	pending v3SeaLedgerDay
	err     error
}

type v3SeaStock struct {
	MassKg [5]int64  `json:"kg"` // Liquid, sea ice, floating snow, iceberg, detached snow.
	HeatJ  [5]string `json:"j"`  // Relative to liquid at 0 °C: solid includes -Lf.
	SSTMK  *int32    `json:"sst_mk"`
}

type v3SeaExchange struct {
	ShortwaveJ         string `json:"sw_j"`
	LongwaveJ          string `json:"lw_j"`
	DrySensibleJ       string `json:"sensible_j"`
	EvaporationLatentJ string `json:"evap_latent_j"`
	EvaporationCarryJ  string `json:"evap_material_sensible_j"`
	PhaseRefundJ       string `json:"phase_refund_j"`
	OpenAreaSeconds    int64  `json:"open_m2_s"`
	IceAreaSeconds     int64  `json:"ice_m2_s"`
	ContactAirBeforeMK int32  `json:"air_before_mk"`
	ContactAirAfterMK  int32  `json:"air_after_mk"`
}

type v3SeaPost struct {
	ID       string              `json:"id"`
	Node     int                 `json:"node"`
	Kind     wetstep.PostingKind `json:"kind"`
	HeatJ    string              `json:"j"`
	MassKg   [4]int64            `json:"kg"`
	Accepted bool                `json:"accepted"`
	Reason   string              `json:"reason,omitempty"`
}

type v3SeaFace struct {
	From, To int
	MassKg   int64  `json:"kg"`
	HeatJ    string `json:"j"`
}

type v3SeaLedgerDay struct {
	Day           int              `json:"day"`
	ElapsedUS     string           `json:"t_us"`
	StateSHA256   string           `json:"state_sha256"`
	ReceiptSHA256 string           `json:"receipt_sha256"`
	CapsuleState  string           `json:"capsule_state_sha256,omitempty"`
	TOASWJ        string           `json:"toa_sw_j,omitempty"`
	TOALWJ        string           `json:"toa_lw_j,omitempty"`
	Stock         []v3SeaStock     `json:"stock"`
	Exchange      []*v3SeaExchange `json:"exchange,omitempty"` // nil for sub-shelf, not a sampled air flux.
	Posts         []v3SeaPost      `json:"posts"`
	Advection     []v3SeaFace      `json:"advection"`
	Diffusion     []v3SeaFace      `json:"diffusion"`
	IcebergDrift  []v3SeaFace      `json:"iceberg"`
	FinalAirMK    []int32          `json:"final_air_mk,omitempty"`
	RunoffHold    [2]string        `json:"upstream_retained_kg_j"`
	ReceiptSizes  [4]int           `json:"receipt_sizes"`
}

func (l *v3SeaLedger) bind(clock *v3FalloutClock, archive string) error {
	file, err := newV3ClockEvidenceFile(l.path, archive)
	if err != nil {
		return err
	}
	l.v3ClockEvidenceFile = file
	l.json = json.NewEncoder(file.gzip)
	l.clock = clock
	l.clock.core.physical.RecordWetExchange()
	return nil
}

func (l *v3SeaLedger) open(h native.History) error {
	grid := l.clock.core.materials.input.Grid
	area := make([]int64, len(grid.Cells))
	for cell, c := range grid.Cells {
		area[cell] = c.AreaM2
	}
	l.pending = v3SeaLedgerDay{Day: 0, RunoffHold: v3SeaRunoffHold(l.clock.current.Core.Runoff)}
	l.pending.Stock, l.err = v3SeaStocks(l.clock.current.Core.Wet.Nodes)
	if l.err != nil {
		return l.err
	}
	return l.json.Encode(struct {
		Schema   string            `json:"schema"`
		World    string            `json:"world"`
		Days     int               `json:"days"`
		Rows     int               `json:"rows"`
		Cols     int               `json:"cols"`
		CellArea []int64           `json:"cell_area_m2"`
		Supports []wetstep.Support `json:"wet_supports"`
	}{
		"origin.earth.sea-ledger/1", string(h.WorldHash), len(h.Days), grid.Rows, grid.Cols, area, l.clock.binding.WetSupports,
	})
}

func (l *v3SeaLedger) stage(actual cloudfallout.DayResult, receipt model.DayReceipt) {
	if l.err != nil {
		return
	}
	day := v3SeaLedgerDay{
		Day:        receipt.Day,
		TOASWJ:     receipt.Budget.Process["heat.absorbed_radiation_j"],
		TOALWJ:     receipt.Budget.Process["heat.outgoing_radiation_j"],
		RunoffHold: v3SeaRunoffHold(actual.State.Core.Runoff),
	}
	day.Stock, l.err = v3SeaStocks(actual.State.Core.Wet.Nodes)
	if l.err != nil {
		return
	}
	supports := l.clock.binding.WetSupports
	surfaces := actual.Trace.Core.Prepared.Surface
	grid := l.clock.core.materials.input.Grid
	wet := actual.Trace.Receivers.FinalWet
	day.ReceiptSizes = [4]int{len(wet.Postings), len(wet.PressureFaces), len(wet.HeatFaces), len(wet.IcebergFaces)}
	if len(day.Stock) != len(supports) || len(surfaces) != len(grid.Cells) ||
		len(actual.Trace.FinalTemperature) != len(grid.Cells) ||
		!slices.Equal(wet.State.Nodes, actual.State.Core.Wet.Nodes) {
		l.err = fmt.Errorf("wet receipts do not cover the closing state")
		return
	}
	day.FinalAirMK = make([]int32, len(grid.Cells))
	day.Exchange = make([]*v3SeaExchange, len(supports))
	have := make([]bool, len(supports))
	for cell, surface := range surfaces {
		day.FinalAirMK[cell] = actual.Trace.FinalTemperature[cell].AirMK
		for _, part := range surface.Wet {
			i := part.Node
			if i < 0 || i >= len(supports) || have[i] || supports[i].Cell != cell || !part.Exchange.Captured {
				l.err = fmt.Errorf("unavailable, duplicate or unbound wet flux at node %d", i)
				return
			}
			have[i] = true
			if supports[i].Class == wetstep.UnderFixedShelf {
				continue
			}
			sw, err := model.WideJFromEnergy(part.WetSW, grid.Cells[cell].AreaM2)
			if err != nil {
				l.err = err
				return
			}
			lw, err := model.WideJFromEnergy(part.WetLW, grid.Cells[cell].AreaM2)
			if err != nil {
				l.err = err
				return
			}
			ex := part.Exchange
			longwave := new(big.Int).Add(lw.BigInt(), ex.LWIntoAir.BigInt())
			evap := new(big.Int).Mul(big.NewInt(part.VaporKg), big.NewInt(-model.VaporizationJPerKg))
			day.Exchange[i] = &v3SeaExchange{
				ShortwaveJ: sw.BigInt().String(), LongwaveJ: longwave.Neg(longwave).String(),
				DrySensibleJ:       ex.SensibleIntoAir.BigInt().Neg(ex.SensibleIntoAir.BigInt()).String(),
				EvaporationLatentJ: evap.String(),
				EvaporationCarryJ:  ex.EvapSensibleIntoAir.BigInt().Neg(ex.EvapSensibleIntoAir.BigInt()).String(),
				PhaseRefundJ:       part.PhaseQuantizationRefundJ.BigInt().Neg(part.PhaseQuantizationRefundJ.BigInt()).String(),
				OpenAreaSeconds:    ex.OpenAreaSeconds, IceAreaSeconds: ex.IceAreaSeconds,
				ContactAirBeforeMK: surface.AirBeforeMK, ContactAirAfterMK: surface.Dry.Temp.AirMK,
			}
		}
	}
	if slices.Contains(have, false) {
		l.err = fmt.Errorf("no real thermal receipt for one or more wet supports")
		return
	}
	for _, p := range wet.Postings {
		day.Posts = append(day.Posts, v3SeaPost{p.ReceiptID, p.Node, p.Kind, p.CounterpartHIntoNodeJ.BigInt().String(),
			[4]int64{p.LiquidKg, p.IceKg, p.FloatingSnowKg, p.IcebergKg}, p.Accepted, p.Reason})
	}
	for _, f := range wet.PressureFaces {
		day.Advection = append(day.Advection, v3SeaFace{f.From, f.To, f.NetLiquidKg, f.LiquidSensibleJ.BigInt().String()})
	}
	for _, f := range wet.HeatFaces {
		day.Diffusion = append(day.Diffusion, v3SeaFace{f.From, f.To, 0, f.J.BigInt().String()})
	}
	for _, f := range wet.IcebergFaces {
		day.IcebergDrift = append(day.IcebergDrift, v3SeaFace{f.From, f.To, f.MassKg, v3SolidHeat(f.ColdJ, f.MassKg)})
	}
	l.pending = day
}

func v3SeaRunoffHold(in []runoff.Liquid) [2]string {
	var mass, heat, count big.Int
	for _, store := range in {
		if store.Kg != 0 {
			mass.Add(&mass, count.SetInt64(store.Kg))
			heat.Add(&heat, store.SensibleJ.BigInt())
		}
	}
	return [2]string{mass.String(), heat.String()}
}

func v3SeaStocks(nodes []wetstep.NodeStock) ([]v3SeaStock, error) {
	out := make([]v3SeaStock, len(nodes))
	for i, n := range nodes {
		s := &out[i]
		s.MassKg = [5]int64{n.Column.LiquidKg, n.Column.IceKg, n.FloatingSnowKg, n.IcebergKg, n.DetachedSnowKg}
		s.HeatJ = [5]string{n.Column.LiquidSensibleJ.BigInt().String(), v3SolidHeat(n.Column.IceSensibleJ, s.MassKg[1]),
			v3SolidHeat(n.FloatingSnowSensibleJ, s.MassKg[2]), v3SolidHeat(n.IcebergSensibleJ, s.MassKg[3]),
			v3SolidHeat(n.DetachedSnowSensibleJ, s.MassKg[4])}
		if n.Column.LiquidKg > 0 {
			temperature, err := dynamicsea.Diagnose(n.Column)
			if err != nil {
				return nil, err
			}
			s.SSTMK = &temperature.LiquidMK
		}
	}
	return out, nil
}

func v3SolidHeat(sensible model.WideJ, mass int64) string {
	fusion := new(big.Int).Mul(big.NewInt(mass), big.NewInt(model.FusionJPerKg))
	return fusion.Sub(sensible.BigInt(), fusion).String()
}

func (l *v3SeaLedger) ack(w V3ClockDay) error {
	if l.err != nil {
		return l.err
	}
	p := &l.pending
	if p.Day != w.Day {
		return fmt.Errorf("earth sea ledger: candidate D%d does not match ACK D%d", p.Day, w.Day)
	}
	p.ElapsedUS, p.StateSHA256, p.ReceiptSHA256 = w.ElapsedUS, w.StateSHA256, w.ReceiptSHA256
	if w.Day <= 3 || w.Day%365 == 0 {
		body, err := json.Marshal(encodeV3ClockState(l.clock.current))
		if err != nil {
			return err
		}
		p.CapsuleState = v2Digest(body)
	}
	return l.json.Encode(p)
}
