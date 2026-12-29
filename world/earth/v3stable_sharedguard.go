package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	nextgate "github.com/origin-realm/origin/world/earth/stability/next"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type v3StableOriginalTotals struct{ WaterKg, HeatJ, CarbonKgC string }

// This path reads original primitive native stores directly, NOT the mapped
// View. It includes each owner once. Metadata, IEEE numerical carries and
// terminal/catchment diagnostic subsets contribute no second material/J.
func v3StableOriginalQuantity(grid model.Grid, state cloudfallout.State) (v3StableOriginalTotals, error) {
	w, h, c := new(big.Int), new(big.Int), new(big.Int)
	if len(state.Core.Dry) != len(grid.Cells) || len(state.Clouds) != len(grid.Cells) {
		return v3StableOriginalTotals{}, fmt.Errorf("C-stable original quantity: incomplete native dry/cloud shape")
	}
	addMass := func(kg int64, latent int64) error {
		if kg < 0 {
			return fmt.Errorf("C-stable original quantity: negative physical material")
		}
		w.Add(w, big.NewInt(kg))
		h.Add(h, new(big.Int).Mul(big.NewInt(kg), big.NewInt(latent)))
		return nil
	}
	addSolid := func(kg int64, cold model.WideJ) error {
		if err := addMass(kg, -model.FusionJPerKg); err != nil {
			return err
		}
		j := cold.BigInt()
		if j.Sign() > 0 || kg == 0 && j.Sign() != 0 {
			return fmt.Errorf("C-stable original quantity: cold enthalpy lacks its actual solid")
		}
		h.Add(h, j)
		return nil
	}
	for cell, d := range state.Core.Dry {
		for _, e := range []model.Energy{d.Heat.Air, d.Heat.Land, d.Heat.FixedIce} {
			j, err := nextgate.WholeEnergy(e, grid.Cells[cell].AreaM2)
			if err != nil || j.BigInt().Sign() < 0 {
				return v3StableOriginalTotals{}, fmt.Errorf("C-stable original quantity: invalid absolute dry H")
			}
			h.Add(h, j.BigInt())
		}
		if err := addMass(d.VaporKg, model.VaporizationJPerKg); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if err := addMass(d.Water.SoilLiquidKg, 0); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if err := addSolid(d.Water.Snow.Kg, d.Water.Snow.ColdJ); err != nil {
			return v3StableOriginalTotals{}, err
		}
		cloud := state.Clouds[cell]
		if err := addMass(cloud.LiquidKg, 0); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if err := addMass(cloud.IceKg, -model.FusionJPerKg); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if d.Flora.LiveKgC < 0 || d.Flora.DetritusKgC < 0 {
			return v3StableOriginalTotals{}, fmt.Errorf("C-stable original quantity: negative live/detritus")
		}
		c.Add(c, big.NewInt(d.Flora.LiveKgC))
		c.Add(c, big.NewInt(d.Flora.DetritusKgC))
	}
	for _, s := range state.Core.Wet.Nodes {
		if err := addMass(s.Column.LiquidKg, 0); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if s.Column.LiquidKg == 0 && s.Column.LiquidSensibleJ != (model.WideJ{}) {
			return v3StableOriginalTotals{}, fmt.Errorf("C-stable original quantity: empty wet liquid retains sensible J")
		}
		h.Add(h, s.Column.LiquidSensibleJ.BigInt())
		for _, p := range []struct {
			kg int64
			j  model.WideJ
		}{{s.Column.IceKg, s.Column.IceSensibleJ}, {s.FloatingSnowKg, s.FloatingSnowSensibleJ}, {s.DetachedSnowKg, s.DetachedSnowSensibleJ}, {s.IcebergKg, s.IcebergSensibleJ}} {
			if err := addSolid(p.kg, p.j); err != nil {
				return v3StableOriginalTotals{}, err
			}
		}
	}
	for _, s := range state.Core.Ice {
		if err := addSolid(s.Snow.Kg, s.Snow.ColdJ); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if err := addSolid(s.SMB.Kg, s.SMB.ColdJ); err != nil {
			return v3StableOriginalTotals{}, err
		}
	}
	for _, s := range state.Core.Runoff {
		if err := addMass(s.Kg, 0); err != nil {
			return v3StableOriginalTotals{}, err
		}
		if s.Kg == 0 && s.SensibleJ != (model.WideJ{}) {
			return v3StableOriginalTotals{}, fmt.Errorf("C-stable original quantity: empty actual terrain pool retains J")
		}
		h.Add(h, s.SensibleJ.BigInt())
	}
	return v3StableOriginalTotals{w.String(), h.String(), c.String()}, nil
}

func (m *v3StableStateMapper) mappedQuantity(view nextgate.View) (v3StableOriginalTotals, error) {
	w, h, c := new(big.Int), new(big.Int), new(big.Int)
	for _, f := range m.fields {
		if f.Kind == nextgate.Temperature {
			continue
		}
		values := view.Values[f.ID]
		if len(values) != len(m.grid.Cells) {
			return v3StableOriginalTotals{}, fmt.Errorf("C-stable mapped quantity: incomplete physical owner")
		}
		for _, word := range values {
			v := word.BigInt()
			switch f.Kind {
			case nextgate.Water:
				w.Add(w, v)
				h.Add(h, new(big.Int).Mul(v, big.NewInt(f.LatentJPerKg)))
			case nextgate.Heat:
				h.Add(h, v)
			case nextgate.Carbon:
				c.Add(c, v)
			}
		}
	}
	return v3StableOriginalTotals{w.String(), h.String(), c.String()}, nil
}

type v3StableGuardQuantity struct {
	ID, Role, Kind, Unit, RawTotal, MaximumDensityExact string
	MaximumCell                                         int
	FixedAreaM2                                         int64
	ChangeLimits                                        [3]string // global/band/cell changes, NOT limits on current stock.
}
type v3StableSharedGuardSnapshot struct {
	Day                                 int
	StateSHA256                         string
	Anchor                              chronos.PrefixAnchor
	Original, Mapped                    v3StableOriginalTotals
	OriginalMappingEqual                bool
	Quantities                          []v3StableGuardQuantity
	IndependentStatus, LongWindowStatus string
}

// SharedGuard is a SMALL real-after-ACK first-year snapshot. It neither opens
// an archive nor pretends D4 supplies a recovered D0 long-window ring. The
// source quantities/strict change criteria are available immediately; the
// 5-pair/10-year decision and an unprovided independent proof remain UNKNOWN.
func (m *v3StableStateMapper) SharedGuard(state cloudfallout.State, final []model.Temperatures, receipt model.DayReceipt, anchor chronos.PrefixAnchor,
	stateSHA func(cloudfallout.State) (string, error), independent func() error) (v3StableSharedGuardSnapshot, error) {
	if anchor.Position == 0 || receipt.Day != int(state.Core.Day) || stateSHA == nil {
		return v3StableSharedGuardSnapshot{}, fmt.Errorf("C-stable SharedGuard: actual committed receipt/anchor/full codec required")
	}
	sha, err := stateSHA(state)
	if err != nil || sha != receipt.StateSHA256 {
		return v3StableSharedGuardSnapshot{}, fmt.Errorf("C-stable SharedGuard: full native state SHA mismatch: %v", err)
	}
	view, err := m.Project(state, final)
	if err != nil {
		return v3StableSharedGuardSnapshot{}, err
	}
	original, err := v3StableOriginalQuantity(m.grid, state)
	if err != nil {
		return v3StableSharedGuardSnapshot{}, err
	}
	mapped, err := m.mappedQuantity(view)
	if err != nil {
		return v3StableSharedGuardSnapshot{}, err
	}
	if original != mapped {
		return v3StableSharedGuardSnapshot{}, fmt.Errorf("C-stable SharedGuard: native original kg/J/C differ from named mapped owners")
	}
	if receipt.Budget.Water.Closing != original.WaterKg || receipt.Budget.Heat.Closing != original.HeatJ || receipt.Budget.Flora.Closing != original.CarbonKgC {
		return v3StableSharedGuardSnapshot{}, fmt.Errorf("C-stable SharedGuard: actual native closing inventory differs from original primitive totals")
	}
	r := v3StableSharedGuardSnapshot{Day: receipt.Day, StateSHA256: sha, Anchor: anchor, Original: original, Mapped: mapped, OriginalMappingEqual: true, IndependentStatus: "unknown: no independent field/source proof bound by this first-stage accessor", LongWindowStatus: "unknown: first-year stage, no restored previous-year/five-pair/ten-year window is claimed"}
	if independent != nil {
		if err := independent(); err != nil {
			return r, err
		}
		r.IndependentStatus = "bound to supplied actual independent proof; author mapping tests are not external acceptance"
	}
	for _, f := range m.fields {
		if f.Kind == nextgate.Temperature {
			continue
		}
		q := v3StableGuardQuantity{ID: f.ID, Role: f.Role, Kind: string(f.Kind), MaximumCell: -1}
		sum, maxValue := new(big.Int), new(big.Rat)
		for cell, word := range view.Values[f.ID] {
			value := word.BigInt()
			sum.Add(sum, value)
			if f.AreaM2[cell] == 0 {
				if value.Sign() != 0 {
					return r, fmt.Errorf("C-stable SharedGuard: original stock has zero supported area")
				}
				continue
			}
			q.FixedAreaM2 += f.AreaM2[cell]
			density := new(big.Rat).SetFrac(new(big.Int).Abs(new(big.Int).Set(value)), big.NewInt(f.AreaM2[cell]))
			if f.Kind == nextgate.Carbon {
				density.Mul(density, big.NewRat(1000, 1))
			}
			if q.MaximumCell < 0 || density.Cmp(maxValue) > 0 {
				q.MaximumCell = cell
				maxValue.Set(density)
			}
		}
		q.RawTotal = sum.String()
		q.MaximumDensityExact = maxValue.RatString()
		switch f.Kind {
		case nextgate.Water:
			q.Unit = "mm = kg/m2"
			q.ChangeLimits = [3]string{"1", "5", "20"}
			if f.Role == "vapor" || f.Role == "cloud-liquid" || f.Role == "cloud-ice" {
				q.ChangeLimits = [3]string{"1/10", "1/2", "2"}
			}
		case nextgate.Carbon:
			q.Unit = "gC/m2"
			q.ChangeLimits = [3]string{"1", "5", "20"}
		case nextgate.Heat:
			q.Unit = "raw total J; diagnostic |J|/fixed m2"
			q.ChangeLimits = [3]string{"annual-net 1/10 W/m2-global", "not an invented stock cap", "not an invented stock cap"}
		}
		r.Quantities = append(r.Quantities, q)
	}
	return r, nil
}
