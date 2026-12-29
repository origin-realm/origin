package v3audit

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
)

func (a *Auditor) checkSurface(cell int, c model.Cell, old v3.State, t v3.Trace, sw, lw *big.Int) error {
	s := t.Prepared.Surface[cell]
	if s.Dry.Heat.Sea != (model.Energy{}) {
		return fmt.Errorf("V3 audit: second marine heat owner on dry grid")
	}
	var posts []wetstep.Posting
	var wetSW, wetLW, airCredit big.Int
	expected := a.wetByCell[cell]
	if len(s.Wet) != len(expected) {
		return fmt.Errorf("V3 audit cell %d: omitted wet thermal support", cell)
	}
	previous := -1
	for index, r := range s.Wet {
		if r.Node != expected[index] {
			return fmt.Errorf("V3 audit: local thermal support changed identity/order")
		}
		if r.Node <= previous || r.Node < 0 || r.Node >= len(a.wet.nodes) || a.wet.nodes[r.Node].Cell != cell || r.Opening != old.Wet.Nodes[r.Node] {
			return fmt.Errorf("V3 audit: changed wet thermal source")
		}
		previous = r.Node
		var mass big.Int
		for _, p := range r.Posts {
			if p.Node != r.Node {
				return fmt.Errorf("V3 audit: local thermal posting changed node")
			}
			switch p.Kind {
			case wetstep.HeatOnly, wetstep.PaidPhase, wetstep.FloatingSnowMelt:
			case wetstep.LiquidEvaporation:
				mass.Sub(&mass, number(p.LiquidKg))
			case wetstep.IceSublimation:
				mass.Sub(&mass, number(p.IceKg))
			case wetstep.SnowSublimation:
				mass.Sub(&mass, number(p.FloatingSnowKg))
			default:
				return fmt.Errorf("V3 audit: later water funded opening wet evaporation")
			}
			if p.IcebergKg != 0 || p.IcebergSensibleJ != (model.WideJ{}) {
				return fmt.Errorf("V3-A audit: inactive iceberg drift/melt/cold exchange appeared")
			}
		}
		if err := same("actual wet vapor", number(r.VaporKg), &mass); err != nil {
			return err
		}
		before, after := stockPools(r.Opening), stockPools(r.Closing)
		left := sum(difference(after.enthalpy(), before.enthalpy()), multiply(r.VaporKg, vaporization), joules(r.AirSensibleJ))
		if err := same(fmt.Sprintf("node %d local actual radiation/air/vapor", r.Node), left, difference(energy(r.WetSW, c.AreaM2), energy(r.WetLW, c.AreaM2))); err != nil {
			return err
		}
		posts = append(posts, r.Posts...)
		wetSW.Add(&wetSW, energy(r.WetSW, c.AreaM2))
		wetLW.Add(&wetLW, energy(r.WetLW, c.AreaM2))
		airCredit.Add(&airCredit, joules(r.AirSensibleJ))
	}
	// Check each actual local quoted endpoint, not merely its daily net.
	for _, r := range s.Wet {
		if r.Closing != t.LocalQuote.Nodes[r.Node] {
			return fmt.Errorf("V3 audit: thermal closing differs from independently checked complete preview")
		}
	}
	b := s.Dry.Bands
	if err := same("wet SW columns", energy(b.WetSW, c.AreaM2), &wetSW); err != nil {
		return err
	}
	if err := same("wet LW columns", energy(b.WetLW, c.AreaM2), &wetLW); err != nil {
		return err
	}
	dryNext := v3.DryHeat{Air: s.Dry.Heat.Air, Land: s.Dry.Heat.Land, FixedIce: s.Dry.Heat.Ice}
	dryNet := difference(difference(dryEnergy(dryNext, c.AreaM2), dryEnergy(old.Dry[cell].Heat, c.AreaM2)), &airCredit)
	if err := same("dry radiative and internally paired exchange", dryNet, sum(energy(b.AirSW, c.AreaM2), energy(b.SolidSW, c.AreaM2), negative(energy(b.AirLW, c.AreaM2)), negative(energy(b.SolidLW, c.AreaM2)))); err != nil {
		return err
	}
	for _, e := range []model.Energy{b.AirSW, b.SolidSW, b.WetSW} {
		if !canonical(e, c.AreaM2) || energy(e, c.AreaM2).Sign() < 0 {
			return fmt.Errorf("invalid absorbed radiation")
		}
		sw.Add(sw, energy(e, c.AreaM2))
	}
	for _, e := range []model.Energy{b.AirLW, b.SolidLW, b.WetLW} {
		if !canonical(e, c.AreaM2) || energy(e, c.AreaM2).Sign() < 0 {
			return fmt.Errorf("invalid outgoing radiation")
		}
		lw.Add(lw, energy(e, c.AreaM2))
	}
	return nil
}

func checkAir(g model.Grid, t v3.Trace) error {
	n := len(g.Cells)
	if t.Air.Substeps < 1 {
		return fmt.Errorf("V3 audit: air has no declared interval")
	}
	expected := make(map[[2]int]bool, 2*n)
	for row := 0; row < g.Rows; row++ {
		for col := 0; col < g.Cols; col++ {
			i := row*g.Cols + col
			j := row*g.Cols + (col+1)%g.Cols
			if i != j {
				expected[[2]int{min(i, j), max(i, j)}] = true
			}
			if row+1 < g.Rows {
				expected[[2]int{i, i + g.Cols}] = true
			}
		}
	}
	if len(t.Air.Faces) != len(expected) {
		return fmt.Errorf("V3 audit: omitted/extra atmosphere faces")
	}
	j, v := make([]big.Int, n), make([]big.Int, n)
	for i, c := range g.Cells {
		j[i].Set(energy(t.Prepared.Dry[i].Heat.Air, c.AreaM2))
		v[i].SetInt64(t.Prepared.Dry[i].VaporKg)
	}
	for _, f := range t.Air.Faces {
		key := [2]int{f.From, f.To}
		if f.From >= f.To || !expected[key] {
			return fmt.Errorf("V3 audit: duplicate/wrong atmosphere face")
		}
		delete(expected, key)
		j[f.From].Sub(&j[f.From], joules(f.DryAirJ))
		j[f.To].Add(&j[f.To], joules(f.DryAirJ))
		v[f.From].Sub(&v[f.From], number(f.VaporKg))
		v[f.To].Add(&v[f.To], number(f.VaporKg))
	}
	for i, c := range g.Cells {
		if err := same("air actual post-face J", energy(t.Air.Air[i], c.AreaM2), &j[i]); err != nil {
			return err
		}
		if err := same("air actual post-face vapor", number(t.Air.VaporKg[i]), &v[i]); err != nil {
			return err
		}
		if v[i].Sign() < 0 {
			return fmt.Errorf("negative post-face vapor")
		}
	}
	var prefix []wetstep.Posting
	for _, s := range t.Prepared.Surface {
		for _, w := range s.Wet {
			prefix = append(prefix, w.Posts...)
		}
	}
	if !slices.Equal(prefix, t.Prepared.LocalPosts) {
		return fmt.Errorf("V3 audit: paid local prefix is not complete surface receipt list")
	}
	return nil
}
