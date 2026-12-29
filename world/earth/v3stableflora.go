package earth

import (
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

var v3StableFloraCells = [...]int{1585, 1283, 1300, 2180, 962}

type v3StableFloraPoint struct {
	Cell, Row, Col                                                                           int
	BareAreaM2                                                                               int64
	OpeningSoilKg, AfterEvaporationKg, FinalAfterPrecipitationAndMeltKg                      int64
	RainKg, SnowKg, SoilEvaporatedKg, ExtraRainKg, ExtraSnowKg                               int64
	GPPKgC, AutotrophicRespirationKgC, DetritusRespirationKgC, TurnoverKgC, LiveKgC, DeadKgC int64
}

type v3StableFloraMonth struct {
	Cell, Row, Col, Count, ExpectedDays                                                     int
	BareAreaM2                                                                              int64
	OpeningSoilKg, FinalSoilKg, ClosingLiveKgC, ClosingDeadKgC                              int64
	RainKg, SnowKg, SoilEvaporatedKg, ExtraRainKg, ExtraSnowKg                              int64
	SumDailyOpeningSoilKg, SumAfterActualEvaporationKg, SumFinalAfterPrecipitationAndMeltKg int64
	GPPKgC, AutotrophicRespirationKgC, DetritusRespirationKgC, TurnoverKgC                  int64
	ZeroOpeningSoilWithGPPDays, ZeroFinalSoilWithGPPDays                                    int
}

type v3StableVegetation struct {
	month [len(v3StableFloraCells)]v3StableFloraMonth
}

func atV3StableMonthEnd(day int) bool {
	date := calendarFor(day)
	return date.DayOfMonth == monthDays[date.Month-1]
}

func captureV3StableFlora(grid model.Grid, before cloudfallout.State, result cloudfallout.DayResult) []v3StableFloraPoint {
	n := len(grid.Cells)
	t := result.Trace
	if grid.Rows != 36 || grid.Cols != 72 || len(before.Core.Dry) != n || len(t.Core.Prepared.DryEvap) != n ||
		len(t.Core.FinalDry.BareDeposits) != n || len(t.Core.FinalDry.Flora) != n || len(result.State.Core.Dry) != n {
		return nil
	}
	samples := make([]v3StableFloraPoint, 0, len(v3StableFloraCells))
	for _, cell := range v3StableFloraCells {
		g := grid.Cells[cell]
		if g.BareLandAreaM2() == 0 {
			continue
		}
		e, deposit, flora := t.Core.Prepared.DryEvap[cell], t.Core.FinalDry.BareDeposits[cell], t.Core.FinalDry.Flora[cell]
		p := v3StableFloraPoint{Cell: cell, Row: g.Row, Col: g.Col, BareAreaM2: g.BareLandAreaM2(),
			OpeningSoilKg: before.Core.Dry[cell].Water.SoilLiquidKg, AfterEvaporationKg: e.Stock.SoilLiquidKg,
			FinalAfterPrecipitationAndMeltKg: result.State.Core.Dry[cell].Water.SoilLiquidKg,
			RainKg:                           deposit.RainKg, SnowKg: deposit.Snowfall.Kg, SoilEvaporatedKg: e.LiquidEvaporatedKg,
			GPPKgC: flora.Flux.AssimilationKgC, AutotrophicRespirationKgC: flora.Flux.AutotrophicRespirationKgC,
			DetritusRespirationKgC: flora.Flux.DetritusRespirationKgC, TurnoverKgC: flora.Flux.TurnoverKgC,
			LiveKgC: flora.State.LiveKgC, DeadKgC: flora.State.DetritusKgC}
		for _, bare := range t.Receivers.MaterialBare {
			if bare.Offer.Cell != cell {
				continue
			}
			for _, r := range bare.Actual.Receipts {
				if r.Accepted {
					p.RainKg += r.LiquidKg
					p.SnowKg += r.IceKg
					if r.Extra {
						p.ExtraRainKg += r.LiquidKg
						p.ExtraSnowKg += r.IceKg
					}
				}
			}
		}
		samples = append(samples, p)
	}
	return samples
}

func (v *v3StableVegetation) commit(day int, points []v3StableFloraPoint) []v3StableFloraMonth {
	for i, cell := range v3StableFloraCells {
		for _, p := range points {
			if p.Cell != cell {
				continue
			}
			m := &v.month[i]
			if m.Count == 0 {
				*m = v3StableFloraMonth{Cell: cell, Row: p.Row, Col: p.Col, BareAreaM2: p.BareAreaM2,
					OpeningSoilKg: p.OpeningSoilKg, ExpectedDays: monthDays[calendarFor(day).Month-1]}
			}
			m.Count++
			m.RainKg += p.RainKg
			m.SnowKg += p.SnowKg
			m.ExtraRainKg += p.ExtraRainKg
			m.ExtraSnowKg += p.ExtraSnowKg
			m.SoilEvaporatedKg += p.SoilEvaporatedKg
			m.SumDailyOpeningSoilKg += p.OpeningSoilKg
			m.SumAfterActualEvaporationKg += p.AfterEvaporationKg
			m.SumFinalAfterPrecipitationAndMeltKg += p.FinalAfterPrecipitationAndMeltKg
			m.FinalSoilKg, m.ClosingLiveKgC, m.ClosingDeadKgC = p.FinalAfterPrecipitationAndMeltKg, p.LiveKgC, p.DeadKgC
			m.GPPKgC += p.GPPKgC
			m.AutotrophicRespirationKgC += p.AutotrophicRespirationKgC
			m.DetritusRespirationKgC += p.DetritusRespirationKgC
			m.TurnoverKgC += p.TurnoverKgC
			if p.GPPKgC > 0 && p.OpeningSoilKg == 0 {
				m.ZeroOpeningSoilWithGPPDays++
			}
			if p.GPPKgC > 0 && p.FinalAfterPrecipitationAndMeltKg == 0 {
				m.ZeroFinalSoilWithGPPDays++
			}
			break
		}
	}
	if !atV3StableMonthEnd(day) {
		return nil
	}
	complete := make([]v3StableFloraMonth, 0, len(v.month))
	for _, m := range v.month {
		if m.Count > 0 {
			complete = append(complete, m)
		}
	}
	v.month = [len(v3StableFloraCells)]v3StableFloraMonth{}
	return complete
}
