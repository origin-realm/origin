package v3audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
)

// New opt-in context only. Complete source journals are in the actual v3 trace;
// supplied grants cannot establish authority without their independent replay.
type CloudStableContext struct {
	CloudAuditContext
	SimpleContacts []wetstep.SimpleContactGrant
}

func (a *Auditor) AuditCloudCoreStable(g model.Grid, before, after v3.State, forcing []model.Forcing, drivers []model.V2Drivers, t v3.Trace, ctx CloudStableContext) (CloudCoreReport, error) {
	if before.Wet.Scheme != "origin.earth.wetstep/simple-float-1" || after.Wet.Scheme != before.Wet.Scheme || len(ctx.Residual) != len(g.Cells) || len(ctx.LocalOpeningQuote.Nodes) != len(a.wet.nodes) || len(ctx.PostCloudQuote.Nodes) != len(a.wet.nodes) {
		return CloudCoreReport{}, fmt.Errorf("cloud stable audit: actual Simple cuts/residual ownership are missing")
	}
	for cell, c := range g.Cells {
		if c.BareLandAreaM2() > 0 {
			if _, ok := ctx.BarePrior[cell]; !ok {
				return CloudCoreReport{}, fmt.Errorf("cloud stable audit: bare actual consumed prior missing")
			}
		}
	}
	for _, s := range a.ice {
		if _, ok := ctx.FixedPrior[s.ID]; !ok {
			return CloudCoreReport{}, fmt.Errorf("cloud stable audit: fixed actual consumed prior missing")
		}
	}
	if _, _, err := cloudBoundary(ctx.CloudAuditContext); err != nil {
		return CloudCoreReport{}, err
	}
	b, err := a.auditCloudCoreStable(g, before, after, forcing, drivers, t, ctx)
	return CloudCoreReport{StockBoundary: b}, err
}

func (a *Auditor) cloudStableInventory(g model.Grid, s v3.State) (*big.Int, *big.Int, *big.Int, error) {
	if len(s.Dry) != len(g.Cells) || len(s.Runoff) != len(a.terrain) || len(s.Ice) != len(a.ice) {
		return nil, nil, nil, fmt.Errorf("cloud stable inventory: incomplete actual owner dimensions")
	}
	if err := a.wet.checkSimpleState(s.Wet); err != nil {
		return nil, nil, nil, err
	}
	w, h, c := new(big.Int), new(big.Int), new(big.Int)
	for i, d := range s.Dry {
		if d.VaporKg < 0 || d.Water.SoilLiquidKg < 0 || !validSolid(d.Water.Snow) || d.Flora.LiveKgC < 0 || d.Flora.DetritusKgC < 0 {
			return nil, nil, nil, fmt.Errorf("cloud stable inventory: invalid dry owner")
		}
		w.Add(w, sum(number(d.VaporKg), number(d.Water.SoilLiquidKg), number(d.Water.Snow.Kg)))
		h.Add(h, sum(dryEnergy(d.Heat, g.Cells[i].AreaM2), multiply(d.VaporKg, vaporization), parcelH(d.Water.Snow)))
		c.Add(c, sum(number(d.Flora.LiveKgC), number(d.Flora.DetritusKgC)))
	}
	for _, n := range s.Wet.Nodes {
		x := simpleStockOf(n)
		w.Add(w, x.water())
		h.Add(h, x.enthalpy())
	}
	// A million small signed terms need not allocate a million big.Ints.
	// Accumulate the same unbounded sum; no per-parent regrouping or clamp.
	var term big.Int
	for _, r := range s.Runoff {
		if r.Kg < 0 || r.Kg == 0 && r.SensibleJ != (model.WideJ{}) {
			return nil, nil, nil, fmt.Errorf("cloud stable inventory: invalid actual terrain liquid")
		}
		w.Add(w, term.SetInt64(r.Kg))
		h.Add(h, setJoules(&term, r.SensibleJ))
	}
	for i, r := range s.Ice {
		if r.SupportID != a.ice[i].ID || !validSolid(r.Snow) || !validSolid(r.SMB) {
			return nil, nil, nil, fmt.Errorf("cloud stable inventory: invalid supported solid/cold owner")
		}
		w.Add(w, sum(number(r.Snow.Kg), number(r.SMB.Kg)))
		h.Add(h, sum(parcelH(r.Snow), parcelH(r.SMB)))
	}
	return w, h, c, nil
}
func (a *Auditor) CloudStableInventory(g model.Grid, s v3.State) (waterKg, enthalpyJ, carbonKg string, err error) {
	w, h, c, e := a.cloudStableInventory(g, s)
	if e != nil {
		return "", "", "", e
	}
	return w.String(), h.String(), c.String(), nil
}

// Exact D4 opening pressure comparison. Detached unknown/proved mass loads
// once; proof is not material. Div is FLOOR for negative heads, never Quo.
func simpleOpeningHeadMM(s wetstep.Support, n wetstep.NodeStock) (*big.Int, error) {
	x := simpleStockOf(n)
	if err := validateSimple(s, &x); err != nil {
		return nil, err
	}
	load := difference(x.water(), multiply(s.AreaM2, 50000))
	return load.Div(load, number(s.AreaM2)), nil
}
