package cloudfallout

import (
	"fmt"
	"math/big"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// OrdinaryResult is supplied by the host's original remaining-vapor P path,
// once. It is NOT a completed original B day retroactively rewound/reduced.
// A private adapter must preserve Prepared/Air, accept explicit per-site
// requests and the already-applied bare prior, then route ONE merged parcel.
type OrdinaryResult struct {
	Core            v3.State
	Trace           v3.Trace
	AppliedRequests []ResidualSite
	OrdinaryRunoff  []runoff.RunoffInput // excludes the separately witnessed cloud overflow
	CoreStateSHA256 string
}

type PostCellTrace struct {
	Fall                  CellFallTrace
	OrdinaryAir           model.Energy
	OrdinaryVaporKg       int64
	BeforeAirK, AfterAirK float64
	WindowWitness         cloudc.WindowWitness
	Window                cloud.ThermalWindow
	Adjustment            cloud.DiagnosticResult
	RemainingWindow       cloud.ThermalWindow
	Offer                 cloud.FalloutOfferV3
	RetainedReceipt       cloud.FalloutReceiptV3
	Final                 cloud.DiagnosticResult
	Carry                 cloud.FalloutCarryV3
}

type Candidate struct {
	State                     State
	OpeningCut, BeforePSHA256 string
	OriginalSeam              Seam
	Ordinary                  OrdinaryResult
	Cells                     []PostCellTrace
	// No globally accepted Budget or native ACK is manufactured here. The new
	// full source-aware audit must include cloud receiver/internal transfers.
}

func FinalizeAfterOrdinary(a Applied, o OrdinaryResult) (Candidate, error) {
	if !a.valid {
		return Candidate{}, fmt.Errorf("C fallout: no actual bare landing candidate")
	}
	p := a.plan
	n := len(p.binding.Layout.Cells)
	if o.Core.Day != p.opening.Core.Day+1 || len(o.Core.Dry) != n || o.Trace.OpeningCut != p.seam.OpeningCut || o.CoreStateSHA256 == "" || o.Core.RunoffSHA256 != p.opening.Core.RunoffSHA256 || o.Core.IceSupportsSHA256 != p.opening.Core.IceSupportsSHA256 || o.Core.Wet.GraphSHA256 != p.opening.Core.Wet.GraphSHA256 || o.Core.Wet.RouteSHA256 != p.opening.Core.Wet.RouteSHA256 ||
		!samePrepared(o.Trace.Prepared, p.seam.Prepared) ||
		!slices.Equal(o.AppliedRequests, a.residual) || !slices.Equal(o.Trace.Prepared.Requests, p.seam.Requests) || len(o.Trace.Air.Air) != n || len(o.Trace.Air.VaporKg) != n || len(o.Trace.Plan.Condensation) != n {
		return Candidate{}, fmt.Errorf("C fallout: missing actual once-only residual P/source trace")
	}
	requests := remainingRequestsByCell(n, a.residual)
	for i := range o.Core.Dry {
		if o.Trace.Air.Air[i] != p.seam.Air.Air[i] || o.Trace.Air.VaporKg[i] != p.seam.Air.VaporKg[i] || o.Core.Dry[i].Water.Carry != p.seam.Requests[i].Carry {
			return Candidate{}, fmt.Errorf("C fallout: ordinary path reran air or changed raw rate carry")
		}
		offers, err := water.QuoteCondensationV3(p.seam.Core.Dry[i].VaporKg, requests[i])
		if err != nil {
			return Candidate{}, err
		}
		if !slices.Equal(o.Trace.Plan.Condensation[i].Offers, offers) {
			return Candidate{}, fmt.Errorf("C fallout: ordinary P was not quoted from actual same-site residual requests")
		}
	}
	merged, err := MergeRunoffInputs(a.CloudRunoff(), o.OrdinaryRunoff)
	if err != nil {
		return Candidate{}, err
	}
	if !slices.Equal(merged, o.Trace.Plan.TerrainInputs) {
		return Candidate{}, fmt.Errorf("C fallout: cloud/ordinary runoff was not merged per origin before original intake")
	}
	windows, err := cloudc.NewPostBWindows(p.binding.Layout, p.binding.Columns)
	if err != nil {
		return Candidate{}, err
	}
	// The bound window function is internal and reads only Day and Dry; it
	// cannot change the ordinary cut. The published candidate still owns a
	// separate clone below, before any post-P mutation.
	ws, err := windows(p.seam.OpeningCut, o.CoreStateSHA256, o.Core)
	if err != nil {
		return Candidate{}, err
	}
	next := State{Identity: p.opening.Identity, Core: cloneCore(o.Core), Clouds: make([]cloudc.Inventory, n), Carry: make([]cloud.FalloutCarryV3, n)}
	result := Candidate{State: next, OpeningCut: p.seam.OpeningCut, BeforePSHA256: p.seam.BeforePSHA256, OriginalSeam: p.seam, Ordinary: o, Cells: make([]PostCellTrace, n)}
	for i, column := range p.binding.Columns {
		g := column.Geometry
		settled := a.cells[i].Settled
		actual := cloud.ColumnState{VaporKg: o.Core.Dry[i].VaporKg, Sensible: o.Core.Dry[i].Heat.Air, LiquidCloudKg: settled.State.LiquidCloudKg, IceCloudKg: settled.State.IceCloudKg}
		window, err := windowFromWitness(g.AreaM2, p.seam.OpeningCut, o.CoreStateSHA256, i, actual.Sensible, ws[i], p.opening.Identity.PostAdjustment.WindowRecipeSHA256)
		if err != nil {
			return Candidate{}, err
		}
		post, err := cloud.PrepareV3(p.seam.OpeningCut, g, actual, window)
		if err != nil {
			return Candidate{}, err
		}
		offer := post.Offer()
		receipt := cloud.FalloutReceiptV3{OpeningCut: offer.OpeningCut, OfferID: offer.ID}
		final, err := cloud.SettleV3(post, receipt)
		if err != nil {
			return Candidate{}, err
		}
		carry, err := cloud.FinalizeFalloutCarryV3(settled, final)
		if err != nil {
			return Candidate{}, err
		}
		beforeK, err := cloud.AirTemperatureK(g, actual.Sensible)
		if err != nil {
			return Candidate{}, err
		}
		afterK, err := cloud.AirTemperatureK(g, final.State.Sensible)
		if err != nil {
			return Candidate{}, err
		}
		result.State.Core.Dry[i].Heat.Air, result.State.Core.Dry[i].VaporKg = final.State.Sensible, final.State.VaporKg
		result.State.Clouds[i] = cloudc.Inventory{LiquidKg: final.State.LiquidCloudKg, IceKg: final.State.IceCloudKg}
		result.State.Carry[i] = carry
		result.Cells[i] = PostCellTrace{Fall: a.cells[i], OrdinaryAir: actual.Sensible, OrdinaryVaporKg: actual.VaporKg, BeforeAirK: beforeK, AfterAirK: afterK, WindowWitness: ws[i], Window: window, Adjustment: post.Adjustment(), RemainingWindow: post.RemainingWindow(), Offer: offer, RetainedReceipt: receipt, Final: final, Carry: carry}
	}
	return result, nil
}

func samePrepared(a, b v3.Prepared) bool {
	// This pointwise column contains only integers. In particular, equality
	// of zero-length slices must not equate absent evidence with empty.
	if (a.RunoffDemand == nil) != (b.RunoffDemand == nil) || !slices.Equal(a.RunoffDemand, b.RunoffDemand) {
		return false
	}
	a.RunoffDemand, b.RunoffDemand = nil, nil
	return reflect.DeepEqual(a, b)
}

func remainingRequestsByCell(cells int, residual []ResidualSite) [][]water.WaterV3SiteDemand {
	rows := make([][]water.WaterV3SiteDemand, cells)
	for _, r := range residual {
		if cell := r.Site.Cell; cell >= 0 && cell < cells {
			rows[cell] = append(rows[cell], water.WaterV3SiteDemand{SiteID: r.Site.ID, Requested: r.Vapor})
		}
	}
	return rows
}

// Only converts the unique thermal owner's exact bound receipt into distance;
// this does not implement a second H(T) endpoint or a different C window law.
func windowFromWitness(area int64, cut, sha string, cell int, actual model.Energy, w cloudc.WindowWitness, recipe string) (cloud.ThermalWindow, error) {
	if w.OpeningCut != cut || w.CoreStateSHA256 != sha || w.Cell != cell || w.SettledAir != actual || w.WindowRecipeSHA256 != recipe {
		return cloud.ThermalWindow{}, fmt.Errorf("C fallout: borrowed post-P C window")
	}
	if !w.Available {
		if w.UnavailableReason == "" || w.LowerAirH != (model.Energy{}) || w.UpperAirH != (model.Energy{}) {
			return cloud.ThermalWindow{}, fmt.Errorf("C fallout: unknown window disguised as resource")
		}
		return cloud.ThermalWindow{}, nil
	}
	if w.BoundSource == "" || w.UnavailableReason != "" {
		return cloud.ThermalWindow{}, fmt.Errorf("C fallout: missing exact C bound source")
	}
	h, err := model.WideJFromEnergy(actual, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	lo, err := model.WideJFromEnergy(w.LowerAirH, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	hi, err := model.WideJFromEnergy(w.UpperAirH, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	if lo.High < 0 || hi.BigInt().Cmp(lo.BigInt()) < 0 {
		return cloud.ThermalWindow{}, fmt.Errorf("C fallout: invalid same-B absolute heat bounds")
	}
	warm := new(big.Int).Sub(hi.BigInt(), h.BigInt())
	if warm.Sign() < 0 {
		warm.SetInt64(0)
	}
	cool := new(big.Int).Sub(h.BigInt(), lo.BigInt())
	if cool.Sign() < 0 {
		cool.SetInt64(0)
	}
	ew, err := model.WideJFromBig(warm)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	ec, err := model.WideJFromBig(cool)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	we, err := model.EnergyFromWideJ(ew, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	ce, err := model.EnergyFromWideJ(ec, area)
	return cloud.ThermalWindow{Warming: we, Cooling: ce}, err
}
