package v3audit

import (
	"fmt"
	"math/big"
	"sort"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// CloudAuditContext is supplied only by the NEW full source-aware auditor
// after independently checking old-cloud limits and actual receiver records.
// These are explicit intermediate cuts, not a replacement whole-day before.
type CloudAuditContext struct {
	Residual                                  [][]water.WaterV3SiteDemand
	BarePrior                                 map[int]water.DryStateV3
	FixedPrior                                map[int]water.IceSupportStockV3
	CloudWetPosts                             []wetstep.Posting
	LocalOpeningQuote, PostCloudQuote         wetstep.SourceQuote
	SharedWarmCap                             map[int]model.WideJ
	CloudRunoff, OrdinaryRunoff, MergedRunoff []runoff.RunoffInput
	CloudLiquidKg, CloudIceKg                 string
	VerifyWet                                 func(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, wetstep.Result) error
}
type CloudCoreReport struct{ StockBoundary model.Budget }

// StockBoundary is an INTERNAL cloud->physical-core control-volume report.
// It is not a published world Budget: the outer auditor must add the actual
// opening/closing clouds and post-adjusted air before demanding zero external
// water and radiation-only whole-world enthalpy.
func (a *Auditor) AuditCloudCore(g model.Grid, before, after v3.State, forcing []model.Forcing, drivers []model.V2Drivers, t v3.Trace, ctx CloudAuditContext) (CloudCoreReport, error) {
	if ctx.VerifyWet == nil || len(ctx.Residual) != len(g.Cells) || len(ctx.LocalOpeningQuote.Nodes) != len(a.wet.nodes) || len(ctx.PostCloudQuote.Nodes) != len(a.wet.nodes) {
		return CloudCoreReport{}, fmt.Errorf("cloud audit blocker: real intermediate cuts or independent final wet verifier missing")
	}
	// This first full cloud identity is LEGACY wet only. The new Simple
	// detached/iceberg mode requires its own added receipt/state auditor.
	if before.Wet.Scheme != "origin.earth.wetstep/1" || after.Wet.Scheme != "origin.earth.wetstep/1" {
		return CloudCoreReport{}, fmt.Errorf("cloud audit blocker: Simple wet mode is not part of this full-cloud identity")
	}
	for cell, c := range g.Cells {
		if c.BareLandAreaM2() > 0 {
			if _, ok := ctx.BarePrior[cell]; !ok {
				return CloudCoreReport{}, fmt.Errorf("cloud audit: bare consumed prior missing")
			}
		}
	}
	for _, support := range a.ice {
		if _, ok := ctx.FixedPrior[support.ID]; !ok {
			return CloudCoreReport{}, fmt.Errorf("cloud audit: actual fixed consumed prior missing")
		}
	}
	if _, _, err := cloudBoundary(ctx); err != nil {
		return CloudCoreReport{}, err
	}
	b, err := a.auditCloudCore(g, before, after, forcing, drivers, t, ctx)
	return CloudCoreReport{StockBoundary: b}, err
}
func cloudBoundary(ctx CloudAuditContext) (*big.Int, *big.Int, error) {
	out := make([]*big.Int, 2)
	for i, s := range []string{ctx.CloudLiquidKg, ctx.CloudIceKg} {
		v, ok := new(big.Int).SetString(s, 10)
		if !ok || v.Sign() < 0 || v.String() != s {
			return nil, nil, fmt.Errorf("cloud audit: invalid actual internal old-cloud material boundary")
		}
		out[i] = v
	}
	return out[0], out[1], nil
}
func (a *Auditor) cloudInventory(g model.Grid, s v3.State) (*big.Int, *big.Int, *big.Int, error) {
	if s.Wet.Scheme != "origin.earth.wetstep/1" {
		return nil, nil, nil, fmt.Errorf("cloud audit: unknown physical inventory scheme")
	}
	return a.inventory(g, s)
}
func (a *Auditor) CloudInventory(g model.Grid, s v3.State) (waterKg, enthalpyJ, carbonKg string, err error) {
	w, h, c, e := a.cloudInventory(g, s)
	if e != nil {
		return "", "", "", e
	}
	return w.String(), h.String(), c.String(), nil
}

func (a *Auditor) CloudOriginalSites(g model.Grid) ([]v3.SurfaceSite, error) {
	x, err := a.sites(g)
	if err != nil {
		return nil, err
	}
	var out []v3.SurfaceSite
	for cell, list := range x {
		for _, p := range list {
			s := v3.SurfaceSite{ID: p.id, Cell: cell, AreaM2: p.area, SourceID: -1, WetNode: -1}
			switch p.kind {
			case bareExposure:
				s.Kind = "bare"
			case wetExposure:
				s.Kind = "wet"
				s.WetNode = p.index
			case fixedExposure:
				q := a.ice[p.index]
				s.Kind = "grounded-ice"
				if q.Kind == water.ShelfIceSupport {
					s.Kind = "fixed-shelf"
				}
				s.SourceID = q.ID
			default:
				return nil, fmt.Errorf("cloud audit: unknown immutable physical surface")
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// Combine actual named cloud and ordinary parcels ONCE per original owner;
// exact source prefixing happens only after this function, never twice.
func cloudMergeInputs(a, b []runoff.RunoffInput) ([]runoff.RunoffInput, error) {
	type amount struct{ m, j big.Int }
	by := map[runoff.RunoffOrigin]*amount{}
	for _, list := range [][]runoff.RunoffInput{a, b} {
		for _, p := range list {
			if p.From.CellID < 0 || p.Parcel.Kg < 0 || p.Parcel.Kg == 0 && p.Parcel.SensibleJ != (model.WideJ{}) {
				return nil, fmt.Errorf("cloud audit: invalid named terrain parcel")
			}
			if p.From.Surface == runoff.BareLandSurface {
				if p.From.IceSupportID != -1 {
					return nil, fmt.Errorf("cloud audit: bare terrain owner acquired fixed ID")
				}
			} else if (p.From.Surface != runoff.GroundedIceSurface && p.From.Surface != runoff.ShelfTopSurface) || p.From.IceSupportID < 0 {
				return nil, fmt.Errorf("cloud audit: terrain input lost its original source kind")
			}
			if p.Parcel.Kg == 0 {
				continue
			}
			q := by[p.From]
			if q == nil {
				q = &amount{}
				by[p.From] = q
			}
			q.m.Add(&q.m, number(p.Parcel.Kg))
			q.j.Add(&q.j, joules(p.Parcel.SensibleJ))
			if !q.m.IsInt64() || q.j.Cmp(new(big.Int).Neg(new(big.Int).Lsh(number(1), 127))) < 0 || q.j.Cmp(new(big.Int).Lsh(number(1), 127)) >= 0 {
				return nil, fmt.Errorf("cloud audit: merged terrain parcel exceeds representation")
			}
		}
	}
	out := make([]runoff.RunoffInput, 0, len(by))
	for o, q := range by {
		sensibleJ, err := encodeWords(&q.j)
		if err != nil {
			return nil, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		out = append(out, runoff.RunoffInput{From: o, Parcel: runoff.Liquid{Kg: q.m.Int64(), SensibleJ: sensibleJ}})
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i].From, out[j].From
		if x.CellID != y.CellID {
			return x.CellID < y.CellID
		}
		if x.Surface != y.Surface {
			return x.Surface < y.Surface
		}
		return x.IceSupportID < y.IceSupportID
	})
	return out, nil
}
func CloudMergeInputs(a, b []runoff.RunoffInput) ([]runoff.RunoffInput, error) {
	return cloudMergeInputs(a, b)
}
func (a *Auditor) CloudSourceArea(origin runoff.RunoffOrigin) (int64, bool) {
	parts, ok := a.origins[origin]
	if !ok {
		return 0, false
	}
	total := new(big.Int)
	for _, p := range parts {
		total.Add(total, number(p.area))
	}
	if !total.IsInt64() || total.Sign() <= 0 {
		return 0, false
	}
	return total.Int64(), true
}
