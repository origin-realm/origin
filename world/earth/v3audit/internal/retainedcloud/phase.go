// Package retainedcloud checks the frozen held-cloud phase common to the C
// audit and the post-P phase of C-fallout. It verifies recorded receipts; it
// must not call the producer's phase solver, windows, or state encoder.
package retainedcloud

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

// CheckCell verifies one adjustment that must retain, not land, cloud.
func CheckCell(area int64, cut, coreSHA, recipe string, c cloudc.CellTrace) error {
	b, a := c.Before, c.Final
	p := a.Phase
	if c.Adjustment != c.Final || a.FallLiquidKg != 0 || a.FallIceKg != 0 || c.Fallout.LiquidKg != 0 || c.Fallout.IceKg != 0 || a.State.VaporKg < 0 || a.State.LiquidCloudKg < 0 || a.State.IceCloudKg < 0 || a.FallBlockedLiquidKg != a.State.LiquidCloudKg || a.FallBlockedIceKg != a.State.IceCloudKg {
		return fmt.Errorf("unbacked fallout, discarded cloud or adjustment rerun/change")
	}
	for _, kg := range []int64{p.CondensedLiquidKg, p.DepositedIceKg, p.ReEvaporatedLiquidKg, p.SublimatedIceKg} {
		if kg < 0 {
			return fmt.Errorf("negative actual cloud phase")
		}
	}
	cond := add(i(p.CondensedLiquidKg), i(p.DepositedIceKg))
	evap := add(i(p.ReEvaporatedLiquidKg), i(p.SublimatedIceKg))
	if cond.Sign() > 0 && evap.Sign() > 0 || cond.Cmp(i(b.VaporKg)) > 0 || p.ReEvaporatedLiquidKg > b.LiquidCloudKg || p.SublimatedIceKg > b.IceCloudKg {
		return fmt.Errorf("phase paid from an absent or future same-day cloud source")
	}
	if err := eq("vapor phase source", i(a.State.VaporKg), add(i(b.VaporKg), new(big.Int).Neg(cond), evap)); err != nil {
		return err
	}
	if err := eq("liquid cloud individual pool", i(a.State.LiquidCloudKg), add(i(b.LiquidCloudKg), i(p.CondensedLiquidKg), i(-p.ReEvaporatedLiquidKg))); err != nil {
		return err
	}
	if err := eq("ice cloud individual pool", i(a.State.IceCloudKg), add(i(b.IceCloudKg), i(p.DepositedIceKg), i(-p.SublimatedIceKg))); err != nil {
		return err
	}
	oldH, err := Whole(b.Sensible, area)
	if err != nil {
		return err
	}
	newH, err := Whole(a.State.Sensible, area)
	if err != nil || newH.Sign() <= 0 {
		return fmt.Errorf("noncanonical/nonpositive actual air heat")
	}
	claim, err := Whole(p.SensibleDelta, area)
	if err != nil {
		return err
	}
	warm := add(mul(p.CondensedLiquidKg, VaporJ), mul(p.DepositedIceKg, VaporJ+FusionJ))
	cool := add(mul(p.ReEvaporatedLiquidKg, VaporJ), mul(p.SublimatedIceKg, VaporJ+FusionJ))
	delta := sub(warm, cool)
	if err := eq("actual air phase heat", sub(newH, oldH), delta); err != nil {
		return err
	}
	if err := eq("declared phase heat", claim, delta); err != nil {
		return err
	}
	if err := checkWindow(area, cut, coreSHA, recipe, c, warm, cool, delta); err != nil {
		return err
	}
	if c.Offer.OpeningCut != cut || c.Offer.ID != offerSHA(cut, c) || c.Fallout.OpeningCut != cut || c.Fallout.OfferID != c.Offer.ID || c.Offer.LiquidKg != a.State.LiquidCloudKg || c.Offer.IceKg != a.State.IceCloudKg {
		return fmt.Errorf("cloud offer/cut did not retain the actual independent post-adjustment pools")
	}
	beforeK := AirK(c.Column.Geometry, b.Sensible)
	afterK := AirK(c.Column.Geometry, a.State.Sensible)
	if !PositiveFinite(beforeK) || !PositiveFinite(afterK) || c.BeforeAirK != beforeK || c.AfterAirK != afterK {
		return fmt.Errorf("diagnostic temperature changed B's same-capacity H convention")
	}
	// Shared-profile consistency is not an external scientific validation and
	// does not rerun the actual phase solver or prescribe a climate PR event.
	d0, err := cloud.DiagnoseV3(c.Column.Geometry, b.Sensible, b.VaporKg)
	if err != nil {
		return err
	}
	d1, err := cloud.DiagnoseV3(c.Column.Geometry, a.State.Sensible, a.State.VaporKg)
	if err != nil {
		return err
	}
	if a.CapacityAvailable != d0.Available {
		return fmt.Errorf("conditional capacity availability was changed/clipped")
	}
	if d0.Available {
		reEvap := i(max(0, d1.CapacityKg-a.State.VaporKg))
		cloudKg := add(i(a.State.LiquidCloudKg), i(a.State.IceCloudKg))
		if cloudKg.Cmp(reEvap) < 0 {
			reEvap = cloudKg
		}
		if !d1.Available || a.InitialCapacityKg != d0.CapacityKg || a.FinalCapacityKg != d1.CapacityKg || a.UnresolvedSupersaturationKg != max(0, a.State.VaporKg-d1.CapacityKg) || reEvap.Cmp(i(a.UnresolvedReEvaporationKg)) != 0 {
			return fmt.Errorf("actual conditional capacity/unresolved inventory diagnostic differs")
		}
		if err := CheckPhaseFrontier(c); err != nil {
			return err
		}
	} else if cond.Sign() != 0 || evap.Sign() != 0 || a.InitialCapacityKg != 0 || a.FinalCapacityKg != 0 || a.UnresolvedSupersaturationKg != 0 || a.UnresolvedReEvaporationKg != 0 {
		return fmt.Errorf("unknown capacity created phase movement or silently dropped cloud")
	}
	return eq("cell H+LvV-LfI", add(newH, mul(a.State.VaporKg, VaporJ), mul(a.State.IceCloudKg, -FusionJ)), add(oldH, mul(b.VaporKg, VaporJ), mul(b.IceCloudKg, -FusionJ)))
}

// CheckPhaseFrontier checks the receipt's ordered phase frontier with adjacent whole kilograms,
// not another root solve. Condensation is the FIRST kg crossing saturation
// (or the last affordable/domain-supported kg); evaporation is the LAST kg
// staying below saturation. Therefore a small legitimate condensation
// overshoot is retained, while an honestly accounted underpayment is rejected.
// Capacity remains a shared-profile consistency diagnostic, not independent
// observational validation. No producer phase or window helper is called.
func CheckPhaseFrontier(c cloudc.CellTrace) error {
	g := c.Column.Geometry
	p := c.Final.Phase
	state := c.Before
	warm, err := Whole(c.Window.Warming, g.AreaM2)
	if err != nil {
		return err
	}
	cool, err := Whole(c.Window.Cooling, g.AreaM2)
	if err != nil {
		return err
	}
	trial := func(amount, unit int64) (cloud.ColumnState, bool, error) {
		h, err := Whole(state.Sensible, g.AreaM2)
		if err != nil {
			return cloud.ColumnState{}, false, err
		}
		h.Add(h, mul(amount, unit))
		e, err := Encode(h, g.AreaM2)
		if err != nil {
			return cloud.ColumnState{}, false, err
		}
		v := sub(i(state.VaporKg), i(amount))
		if !v.IsInt64() || v.Sign() < 0 {
			return cloud.ColumnState{}, false, nil
		}
		s := state
		s.Sensible = e
		s.VaporKg = v.Int64()
		t := AirK(g, e)
		return s, PositiveFinite(t) && t >= 123 && t < 332, nil
	}
	capacity := func(s cloud.ColumnState) (int64, error) {
		d, err := cloud.DiagnoseV3(g, s.Sensible, s.VaporKg)
		if err != nil {
			return 0, err
		}
		if !d.Available {
			return 0, fmt.Errorf("phase frontier left the declared capacity domain")
		}
		return d.CapacityKg, nil
	}
	condense := func(amount, unit int64, highest float64) error {
		cap, err := capacity(state)
		if err != nil {
			return err
		}
		if state.VaporKg <= cap {
			if amount != 0 {
				return fmt.Errorf("condensation paid after saturation was already crossed")
			}
			return nil
		}
		allowed := func(k int64) (cloud.ColumnState, bool, error) {
			if k < 0 || k > state.VaporKg || mul(k, unit).Cmp(warm) > 0 {
				return cloud.ColumnState{}, false, nil
			}
			s, ok, err := trial(k, unit)
			return s, ok && AirK(g, s.Sensible) <= highest, err
		}
		s, ok, err := allowed(amount)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("condensation exceeded its true vapor/heat/phase-domain resource")
		}
		cap, err = capacity(s)
		if err != nil {
			return err
		}
		if s.VaporKg <= cap {
			if amount > 0 {
				prior, _, err := allowed(amount - 1)
				if err != nil {
					return err
				}
				pcap, err := capacity(prior)
				if err != nil {
					return err
				}
				if prior.VaporKg <= pcap {
					return fmt.Errorf("condensation passed the first whole-kg saturation crossing")
				}
			}
		} else if amount < math.MaxInt64 {
			_, next, err := allowed(amount + 1)
			if err != nil {
				return err
			}
			if next {
				return fmt.Errorf("condensation stopped with another payable domain-supported kg")
			}
		}
		cost := mul(amount, unit)
		warm.Sub(warm, cost)
		cool.Add(cool, cost)
		state = s
		return nil
	}
	evaporate := func(amount, stock, unit int64) error {
		allowed := func(k int64) (cloud.ColumnState, bool, error) {
			if k < 0 || k > stock || mul(k, unit).Cmp(cool) > 0 {
				return cloud.ColumnState{}, false, nil
			}
			s, ok, err := trial(-k, unit)
			if err != nil || !ok {
				return s, false, err
			}
			cap, err := capacity(s)
			return s, err == nil && s.VaporKg <= cap, err
		}
		s, ok, err := allowed(amount)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("re-evaporation exceeded actual old cloud/heat or crossed saturation")
		}
		if amount < stock {
			_, next, err := allowed(amount + 1)
			if err != nil {
				return err
			}
			if next {
				return fmt.Errorf("re-evaporation left another payable same-phase old-cloud kg")
			}
		}
		cost := mul(amount, unit)
		cool.Sub(cool, cost)
		warm.Add(warm, cost)
		state = s
		return nil
	}
	initial, err := capacity(state)
	if err != nil {
		return err
	}
	switch {
	case state.VaporKg > initial:
		if p.ReEvaporatedLiquidKg != 0 || p.SublimatedIceKg != 0 {
			return fmt.Errorf("supersaturated branch borrowed old-cloud evaporation")
		}
		if AirK(g, state.Sensible) < 258.15 {
			if err := condense(p.DepositedIceKg, VaporJ+FusionJ, 258.15); err != nil {
				return err
			}
			next, _, err := trial(1, VaporJ)
			if err != nil {
				return err
			}
			if AirK(g, next.Sensible) < 258.15 {
				if p.CondensedLiquidKg != 0 {
					return fmt.Errorf("liquid branch entered before a whole kg could reach the mixed-phase threshold")
				}
				break
			}
		} else if p.DepositedIceKg != 0 {
			return fmt.Errorf("warm-side cloud was paid as cold-side deposition")
		}
		if err := condense(p.CondensedLiquidKg, VaporJ, 332); err != nil {
			return err
		}
	case state.VaporKg < initial:
		if p.CondensedLiquidKg != 0 || p.DepositedIceKg != 0 {
			return fmt.Errorf("undersaturated branch created new cloud")
		}
		if err := evaporate(p.ReEvaporatedLiquidKg, c.Before.LiquidCloudKg, VaporJ); err != nil {
			return err
		}
		if err := evaporate(p.SublimatedIceKg, c.Before.IceCloudKg, VaporJ+FusionJ); err != nil {
			return err
		}
	default:
		if p.CondensedLiquidKg != 0 || p.DepositedIceKg != 0 || p.ReEvaporatedLiquidKg != 0 || p.SublimatedIceKg != 0 {
			return fmt.Errorf("already saturated column made an unrequested phase movement")
		}
	}
	if state.Sensible != c.Final.State.Sensible || state.VaporKg != c.Final.State.VaporKg {
		return fmt.Errorf("ordered phase frontier does not end at the actual persisted air/vapor")
	}
	return nil
}

// PositiveFinite reports whether a value is usable as a physical capacity.
func PositiveFinite(x float64) bool { return x > 0 && !math.IsNaN(x) && !math.IsInf(x, 0) }

// AirK decodes the recorded exact sensible heat using B's capacity.
func AirK(g cloud.ColumnGeometry, e model.Energy) float64 {
	return (float64(e.Jm2) + float64(e.RemJ)/float64(g.AreaM2)) / g.SensibleCapacityJm2K
}
