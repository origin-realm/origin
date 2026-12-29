package cloudcaudit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3audit/internal/retainedcloud"
)

func i(v int64) *big.Int      { return big.NewInt(v) }
func mul(a, b int64) *big.Int { return new(big.Int).Mul(i(a), i(b)) }
func add(v ...*big.Int) *big.Int {
	r := new(big.Int)
	for _, x := range v {
		r.Add(r, x)
	}
	return r
}
func sub(a, b *big.Int) *big.Int { return new(big.Int).Sub(a, b) }
func wide(dst *big.Int, w model.WideJ) {
	auditwhole.DecodeInto(dst, w)
}
func eq(name string, got, want *big.Int) error {
	if got.Cmp(want) != 0 {
		return fmt.Errorf("C independent audit %s: got %s want %s residual %s", name, got, want, sub(got, want))
	}
	return nil
}

func coreInventory(layout model.Grid, s v3.State) (water, heat, carbon *big.Int, err error) {
	water, heat, carbon = new(big.Int), new(big.Int), new(big.Int)
	if len(s.Dry) != len(layout.Cells) {
		err = fmt.Errorf("C independent audit: incomplete original B dry scope")
		return
	}
	var word, decoded, latent big.Int
	addMass := func(kg int64) bool {
		if kg < 0 {
			return false
		}
		word.SetInt64(kg)
		water.Add(water, &word)
		return true
	}
	addJ := func(j model.WideJ) { wide(&decoded, j); heat.Add(heat, &decoded) }
	addSolid := func(kg int64, j model.WideJ) bool {
		if !addMass(kg) {
			return false
		}
		wide(&decoded, j)
		if decoded.Sign() > 0 || kg == 0 && decoded.Sign() != 0 {
			return false
		}
		heat.Add(heat, &decoded)
		latent.Mul(i(kg), i(retainedcloud.FusionJ))
		heat.Sub(heat, &latent)
		return true
	}
	for cell, d := range s.Dry {
		area := layout.Cells[cell].AreaM2
		for _, h := range []model.Energy{d.Heat.Air, d.Heat.Land, d.Heat.FixedIce} {
			v, e := retainedcloud.Whole(h, area)
			if e != nil || v.Sign() < 0 {
				err = fmt.Errorf("C independent audit: invalid original B absolute dry heat")
				return
			}
			heat.Add(heat, v)
		}
		if !addMass(d.VaporKg) || !addMass(d.Water.SoilLiquidKg) || !addSolid(d.Water.Snow.Kg, d.Water.Snow.ColdJ) || d.Flora.LiveKgC < 0 || d.Flora.DetritusKgC < 0 {
			err = fmt.Errorf("C independent audit: invalid original B source pool")
			return
		}
		heat.Add(heat, mul(d.VaporKg, retainedcloud.VaporJ))
		carbon.Add(carbon, add(i(d.Flora.LiveKgC), i(d.Flora.DetritusKgC)))
	}
	for _, p := range s.Wet.Nodes {
		c := p.Column
		if !addMass(c.LiquidKg) || !addSolid(c.IceKg, c.IceSensibleJ) || !addSolid(p.FloatingSnowKg, p.FloatingSnowSensibleJ) || !addSolid(p.IcebergKg, p.IcebergSensibleJ) {
			err = fmt.Errorf("C independent audit: invalid original B wet pool")
			return
		}
		addJ(c.LiquidSensibleJ)
		if c.LiquidKg == 0 && (c.LiquidSensibleJ != (model.WideJ{})) {
			err = fmt.Errorf("C independent audit: empty marine pool retained J")
			return
		}
	}
	for _, p := range s.Runoff {
		if !addMass(p.Kg) || p.Kg == 0 && p.SensibleJ != (model.WideJ{}) {
			err = fmt.Errorf("C independent audit: invalid original B runoff")
			return
		}
		addJ(p.SensibleJ)
	}
	for _, p := range s.Ice {
		if !addSolid(p.Snow.Kg, p.Snow.ColdJ) || !addSolid(p.SMB.Kg, p.SMB.ColdJ) {
			err = fmt.Errorf("C independent audit: invalid original B fixed solid")
			return
		}
	}
	return
}

func decimal(s string) (*big.Int, error) {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.String() != s {
		return nil, fmt.Errorf("C independent audit: malformed exact decimal ledger")
	}
	return v, nil
}
func checkLedger(name string, l model.Ledger, opening, closing, in, out *big.Int) error {
	for _, p := range []struct {
		label, text string
		want        *big.Int
	}{{"opening", l.Opening, opening}, {"closing", l.Closing, closing}, {"in", l.In, in}, {"out", l.Out, out}, {"residual", l.Residual, new(big.Int)}} {
		got, err := decimal(p.text)
		if err != nil {
			return err
		}
		if err := eq(name+" "+p.label, got, p.want); err != nil {
			return err
		}
	}
	return eq(name+" recomputed closure", sub(add(closing, out), add(opening, in)), new(big.Int))
}
