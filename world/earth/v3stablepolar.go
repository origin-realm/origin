package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

// Polar observations must not become forcing. Ld at a station is NOT an
// outgoing flux to space. All fluxes below are accumulated joules. Divide
// the sea-ice sensible term by *ice* m² s, not by the cap's area and day.
type v3PolarCap struct {
	Area           int64  `json:"area_m2"`
	Air            int64  `json:"air_mk_m2"`
	Outgoing       string `json:"outgoing_lw_j"`
	FixedSensible  string `json:"fixed_sensible_up_j"`
	IceSensible    string `json:"sea_ice_sensible_up_j"`
	IceAreaSeconds int64  `json:"sea_ice_m2_s"`
}

type v3PolarCut struct {
	North v3PolarCap `json:"north"`
	South v3PolarCap `json:"south"`
	// Grid g0: Alert 82.518 N 62.281 W is in cell (34,59). The South
	// Pole touches all 72 cells of row 0, not one arbitrary longitude.
	AlertCellMK   int32 `json:"alert_cell_air_mk"`
	SouthRingAir  int64 `json:"south_ring_air_mk_m2"`
	SouthRingArea int64 `json:"south_ring_area_m2"`
}

func observeV3Poles(grid model.Grid, t cloudfallout.FullTrace, receipt model.DayReceipt) (*v3PolarCut, error) {
	surfaces := t.Core.Prepared.Surface
	if grid.Rows != 36 || grid.Cols != 72 || len(grid.Cells) != 36*72 || len(t.FinalTemperature) != len(grid.Cells) || len(surfaces) != len(grid.Cells) {
		return nil, fmt.Errorf("earth polar observation: expected the complete g0 daily cut")
	}
	var out v3PolarCut
	type totals struct{ lw, fixed, ice big.Int }
	var north, south totals
	var globe, lw, amount, rem big.Int
	for i, c := range grid.Cells {
		s := &surfaces[i]
		b := s.Dry.Bands
		add := func(to *big.Int, v model.Energy) {
			amount.Mul(amount.SetInt64(v.Jm2), rem.SetInt64(c.AreaM2))
			to.Add(to, amount.Add(&amount, rem.SetInt64(v.RemJ)))
		}
		lw.SetUint64(0)
		add(&lw, b.AirLW)
		add(&lw, b.SolidLW)
		add(&lw, b.WetLW)
		globe.Add(&globe, &lw)
		var cap *v3PolarCap
		var x *totals
		switch {
		case c.LatitudeMilliDeg >= 80_000:
			cap, x = &out.North, &north
		case c.LatitudeMilliDeg <= -80_000:
			cap, x = &out.South, &south
		default:
			continue
		}
		temperature := t.FinalTemperature[i].AirMK
		if !s.Dry.Exchange.Captured || temperature <= 0 || c.AreaM2 <= 0 || c.Row != i/72 || c.Col != i%72 {
			return nil, fmt.Errorf("earth polar observation: missing g0 exchange, temperature or geometry at cell %d", i)
		}
		cap.Area += c.AreaM2
		cap.Air += c.AreaM2 * int64(temperature)
		x.lw.Add(&x.lw, &lw)
		add(&x.fixed, s.Dry.Exchange.SensibleFixedIntoAir)
		for _, w := range s.Wet {
			e := w.Exchange
			if !e.Captured || e.IceAreaSeconds < 0 || e.IceAreaSeconds == 0 && e.IceSensibleIntoAir != (model.WideJ{}) {
				return nil, fmt.Errorf("earth polar observation: wet node %d lacks its actual exposed ice interval", w.Node)
			}
			cap.IceAreaSeconds += e.IceAreaSeconds
			x.ice.Add(&x.ice, e.IceSensibleIntoAir.BigInt())
		}
		if i == 34*72+59 {
			out.AlertCellMK = temperature
		}
		if c.Row == 0 {
			out.SouthRingAir += int64(temperature) * c.AreaM2
			out.SouthRingArea += c.AreaM2
		}
	}
	if globe.String() != receipt.Budget.Process["heat.outgoing_radiation_j"] || out.AlertCellMK == 0 || out.SouthRingArea == 0 {
		return nil, fmt.Errorf("earth polar observation: totals do not match D%d or a polar station is missing", receipt.Day)
	}
	for cap, x := range map[*v3PolarCap]*totals{&out.North: &north, &out.South: &south} {
		if cap.Area <= 0 || cap.IceAreaSeconds > cap.Area*model.SecondsPerDay {
			return nil, fmt.Errorf("earth polar observation: missing or overbooked polar area")
		}
		cap.Outgoing = x.lw.String()
		cap.FixedSensible = x.fixed.String()
		cap.IceSensible = x.ice.String()
	}
	return &out, nil
}
