package heat

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/heat/seaice"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

const v3MarinePeriods = 8

// WetDemandV3 is already spatially split by the water caller; these are
// upper requests, never paid mass. No facet borrows another's demand or stock.
type WetDemandV3 struct{ LiquidKg, IceKg, SnowKg int64 }

type WetSurfaceV3 struct {
	Node    int
	Support wetstep.Support
	Stock   wetstep.NodeStock
	Demand  WetDemandV3
	// Enabled only by the new wet-step identity that rebalances the same
	// physical postings in the same order before acknowledging the quote.
	SimpleFloatingSnow bool `json:",omitempty"`
}

type WetSurfaceReceiptV3 struct {
	Node                            int
	Opening, Closing                wetstep.NodeStock
	Paid                            WetDemandV3
	IceSkinMK, LiquidSkinMK         int32
	WetSW, WetLW                    model.Energy
	AirSensibleJ                    model.WideJ // Applying the signed fluxes, not a wet-stock residual.
	VaporKg                         int64
	FrozenKg, IceMeltKg, SnowMeltKg int64
	PhaseQuantizationRefundJ        model.WideJ
	Exchange                        WetExchangeTermsV3
	DetachedHeatWindows             []OpenLiquidHeatWindowV3 `json:",omitempty"`
	Posts                           []wetstep.Posting
}

// WetExchangeTermsV3 partitions actual AirSensibleJ into its existing signed
// receipts, positive into Air. In addition to the three fields here, add the
// existing PhaseQuantizationRefundJ once; never add AirSensibleJ again.
// EvapSensibleIntoAir is the net sensible counterpart: the skin's interim
// funding and the material posting cancel the vapor enthalpy upgrade.
type WetExchangeTermsV3 struct {
	Captured                                        bool
	LWIntoAir, SensibleIntoAir, EvapSensibleIntoAir model.WideJ
	// This is a subset of SensibleIntoAir, never an extra entry. The
	// denominator is integrated before each phase step, not at day end.
	IceSensibleIntoAir model.WideJ `json:"-"`
	IceAreaSeconds     int64       `json:"-"`
	OpenAreaSeconds    int64       `json:"-"` // Liquid facet actually quoted, excluding ice and exhausted liquid.
}

// OpenLiquidHeatWindowV3 is evidence, not payment or authorization by itself.
// Area numerators are in m²×900 and refer to opening/closing geometry of this
// exact interval. The newly exposed part was not open during that interval.
// RetainedOpenHeatJ is only the positive already-settled net input to liquid
// on the opening open facet, after evaporation and with no freezing. Callers
// must still establish exclusive overlap and use no more than its local share.
type OpenLiquidHeatWindowV3 struct {
	StartSecond, Seconds                         int64
	CoveredBefore900, CoveredAfter900            int64
	RealLiquidBeforeKg, RealLiquidAfterKg        int64
	DetachedBeforeKg, DetachedAfterKg            int64
	DetachedProvedBeforeKg                       int64
	DetachedPatchBeforeLo, DetachedPatchBeforeHi int64
	RetainedOpenHeatJ                            model.WideJ
	FirstPostingIndex, EndPostingIndex           int // this interval in the same node's actual journal
	RetainedHeatPostingID                        string
}

// VerifyRetainedHeat binds the permission to a pre-existing post and its
// exact whole-joule value, not to a new payment or a wet day-end difference.
func (w OpenLiquidHeatWindowV3) VerifyRetainedHeat(node int, posts []wetstep.Posting) error {
	const seconds = model.SecondsPerDay / v3MarinePeriods
	if node < 0 || w.Seconds != seconds || w.StartSecond < 0 || w.StartSecond > model.SecondsPerDay-seconds ||
		w.StartSecond%seconds != 0 || w.FirstPostingIndex < 0 || w.EndPostingIndex < w.FirstPostingIndex || w.EndPostingIndex > len(posts) ||
		w.RetainedOpenHeatJ.High < 0 {
		return fmt.Errorf("heat V3: invalid original open-water posting interval")
	}
	if w.RetainedOpenHeatJ == (model.WideJ{}) {
		if w.RetainedHeatPostingID != "" {
			return fmt.Errorf("heat V3: zero retained heat cannot name a source posting")
		}
		return nil
	}
	if w.EndPostingIndex == w.FirstPostingIndex {
		return fmt.Errorf("heat V3: positive retained heat has no original posting")
	}
	last := w.EndPostingIndex - 1
	p := posts[last]
	if p.Kind != wetstep.HeatOnly || p.Node != node || w.RetainedHeatPostingID != p.ReceiptID ||
		p.ReceiptID != fmt.Sprintf("thermal:%d:%d", node, last) || p.SupportEvidenceID != openHeatEvidenceID(node, w.StartSecond) ||
		p.LiquidSensibleJ != w.RetainedOpenHeatJ || p.CounterpartHIntoNodeJ != w.RetainedOpenHeatJ ||
		p.LiquidKg != 0 || p.IceKg != 0 || p.FloatingSnowKg != 0 || p.IcebergKg != 0 ||
		p.IceSensibleJ != (model.WideJ{}) || p.FloatingSnowSensibleJ != (model.WideJ{}) || p.IcebergSensibleJ != (model.WideJ{}) ||
		p.IncomingSnowSensibleJ != (model.WideJ{}) || p.MeltHeatIntoNodeJ != (model.WideJ{}) {
		return fmt.Errorf("heat V3: retained open heat differs from its actual interval posting")
	}
	return nil
}

func openHeatEvidenceID(node int, start int64) string {
	return fmt.Sprintf("thermal-open:%d:%d", node, start)
}

type ProvedDetachedHeatV3 struct {
	PatchLo, PatchHi, ReachableLiquidKg int64
	HeatJ                               model.WideJ
}

// ProvedContact selects only the still-open overlap of the existing detached
// source patch and this interval's opening water. It does not assign water or
// heat to unknown detached snow or to ice that recedes during this interval.
func (w OpenLiquidHeatWindowV3) ProvedContact(wetAreaM2 int64) (ProvedDetachedHeatV3, error) {
	if wetAreaM2 <= 0 || wetAreaM2 > math.MaxInt64/int64(v2FullIceKgM2) ||
		w.DetachedProvedBeforeKg < 0 || w.DetachedProvedBeforeKg > w.DetachedBeforeKg {
		return ProvedDetachedHeatV3{}, fmt.Errorf("heat V3: invalid established detached snow footprint")
	}
	if w.DetachedProvedBeforeKg == 0 {
		return ProvedDetachedHeatV3{}, nil
	}
	whole900 := wetAreaM2 * int64(v2FullIceKgM2)
	lo, hi := w.DetachedPatchBeforeLo, w.DetachedPatchBeforeHi
	if lo < 0 || lo >= hi || hi > whole900 {
		return ProvedDetachedHeatV3{}, fmt.Errorf("heat V3: detached snow footprint outside wet support")
	}
	lo = max(lo, w.CoveredBefore900)
	if hi <= lo {
		return ProvedDetachedHeatV3{}, nil
	}
	grant, err := w.ContactHeatJ(wetAreaM2, hi-lo)
	if err != nil || grant == (model.WideJ{}) {
		return ProvedDetachedHeatV3{}, err
	}
	available := min(w.RealLiquidBeforeKg, w.RealLiquidAfterKg)
	local := new(big.Int).Mul(big.NewInt(available), big.NewInt(hi-lo))
	local.Quo(local, big.NewInt(whole900))
	if local.Sign() <= 0 {
		return ProvedDetachedHeatV3{}, nil
	}
	return ProvedDetachedHeatV3{PatchLo: lo, PatchHi: hi, ReachableLiquidKg: local.Int64(), HeatJ: grant}, nil
}

// ContactHeatJ apportions the actual interval input on an already evidenced
// overlap. Positive warmth elsewhere in the node does not enlarge this limit.
func (w OpenLiquidHeatWindowV3) ContactHeatJ(wetAreaM2, overlap900 int64) (model.WideJ, error) {
	if wetAreaM2 <= 0 || wetAreaM2 > math.MaxInt64/int64(v2FullIceKgM2) || overlap900 < 0 ||
		w.StartSecond < 0 || w.Seconds <= 0 || w.Seconds > model.SecondsPerDay || w.StartSecond > model.SecondsPerDay-w.Seconds ||
		w.RealLiquidBeforeKg < 0 || w.RealLiquidAfterKg < 0 || w.RetainedOpenHeatJ.High < 0 {
		return model.WideJ{}, fmt.Errorf("heat V3: invalid same-window open water contact")
	}
	open900 := wetAreaM2*int64(v2FullIceKgM2) - w.CoveredBefore900
	if w.CoveredBefore900 < 0 || open900 < 0 || overlap900 > open900 {
		return model.WideJ{}, fmt.Errorf("heat V3: contact exceeds opening water footprint")
	}
	if overlap900 == 0 || w.RealLiquidBeforeKg == 0 || w.RealLiquidAfterKg == 0 {
		return model.WideJ{}, nil
	}
	grant := new(big.Int).Mul(w.RetainedOpenHeatJ.BigInt(), big.NewInt(overlap900))
	return model.WideJFromBig(grant.Quo(grant, big.NewInt(open900)))
}

type SurfaceResultV3 struct {
	Dry         DrySurfaceV3
	Wet         []WetSurfaceReceiptV3
	AirBeforeMK int32 `json:"-"` // Column air at the same reference as Dry.Temp.AirMK, before wet exchange.
}

// SurfaceV3 quotes the exact local thermal and evaporation receipts for one
// parent. Atmospheric counterpart changes in Dry must be committed only if
// the matching wet receipts are accepted. It neither moves water between
// nodes nor claims an opening for an unknown wet edge.
func (r *V2Radiation) SurfaceV3(cell model.Cell, f model.Forcing, d model.V2Drivers, start DryOpeningV3, wet []WetSurfaceV3) (SurfaceResultV3, error) {
	dry, err := r.BeginSurfaceV3(cell, f, d, start)
	if err != nil {
		return SurfaceResultV3{}, err
	}
	out := SurfaceResultV3{Dry: dry, Wet: make([]WetSurfaceReceiptV3, 0, len(wet))}
	if start.ObserveFluxes && len(wet) > 0 {
		out.AirBeforeMK = dry.Temp.AirMK
	}
	l := dailyLedger{area: cell.AreaM2}
	var exposed, covered int64
	last := -1
	for _, w := range wet {
		if w.Node <= last || w.Support.Cell != cell.Row*(2*cell.GridRows)+cell.Col ||
			w.Support.AreaM2 < 1 || w.Support.AreaM2 > cell.AreaM2-exposed-covered {
			return SurfaceResultV3{}, fmt.Errorf("heat V3: noncanonical wet support")
		}
		last = w.Node
		switch w.Support.Class {
		case wetstep.CertifiedOpen, wetstep.UnknownClosed:
			exposed += w.Support.AreaM2
		case wetstep.UnderFixedShelf:
			covered += w.Support.AreaM2
		default:
			return SurfaceResultV3{}, fmt.Errorf("heat V3: unknown wet support class")
		}
		p, err := quoteWetV3(cell.AreaM2, dry, w)
		if err != nil {
			return SurfaceResultV3{}, fmt.Errorf("heat V3 wet node %d: %w", w.Node, err)
		}
		energy, err := model.EnergyFromWideJ(p.AirSensibleJ, cell.AreaM2)
		if err != nil {
			return SurfaceResultV3{}, err
		}
		l.add(&out.Dry.Heat.Air, energy)
		l.add(&out.Dry.Bands.WetSW, p.WetSW)
		l.add(&out.Dry.Bands.WetLW, p.WetLW)
		out.Wet = append(out.Wet, p)
	}
	if l.err != nil {
		return SurfaceResultV3{}, l.err
	}
	if !cell.JointKnown || exposed != cell.OpenSeaM2 || covered != cell.NonLandIceM2 {
		return SurfaceResultV3{}, fmt.Errorf("heat V3: wet supports do not cover the exact parent mask")
	}
	out.Dry.Temp, out.Dry.Bounds, err = DiagnoseDryV3(cell, out.Dry.Heat)
	return out, err
}

type wetJournalV3 struct {
	area                    int64
	seal                    WetSurfaceReceiptV3
	remaining               WetDemandV3
	air                     big.Int
	seconds                 float64
	seq                     int
	observeExchange         bool
	airLW, airBulk, airEvap big.Int
	iceBulk                 big.Int
	iceAreaSeconds          int64
	openAreaSeconds         int64
	support                 wetstep.Support
	simpleSnow              bool
}

func quoteWetV3(area int64, dry DrySurfaceV3, w WetSurfaceV3) (WetSurfaceReceiptV3, error) {
	j := wetJournalV3{area: area, remaining: w.Demand, seconds: float64(model.SecondsPerDay / v3MarinePeriods),
		support: w.Support, simpleSnow: w.SimpleFloatingSnow,
		seal: WetSurfaceReceiptV3{Node: w.Node, Opening: w.Stock, Closing: w.Stock}}
	j.observeExchange = dry.Exchange.Captured
	if w.SimpleFloatingSnow {
		balanced, err := wetstep.RebalanceSimpleSnow(w.Support, w.Stock)
		if err != nil {
			return WetSurfaceReceiptV3{}, err
		}
		if balanced != w.Stock {
			return WetSurfaceReceiptV3{}, fmt.Errorf("heat V3: simple floating snow must be settled before first optical/thermal use")
		}
	}
	if min(w.Demand.LiquidKg, w.Demand.IceKg, w.Demand.SnowKg) < 0 || w.Stock.FloatingSnowKg < 0 ||
		w.Stock.FloatingSnowKg == 0 && w.Stock.FloatingSnowSensibleJ != (model.WideJ{}) ||
		w.Stock.FloatingSnowSensibleJ.High >= 0 && w.Stock.FloatingSnowSensibleJ != (model.WideJ{}) ||
		w.Stock.FloatingSnowKg > 0 && w.Stock.Column.IceKg == 0 {
		return WetSurfaceReceiptV3{}, fmt.Errorf("invalid opening wet snow or vapor requests")
	}
	if _, err := dynamicsea.Diagnose(dynamicsea.Column{IceKg: w.Stock.FloatingSnowKg, IceSensibleJ: w.Stock.FloatingSnowSensibleJ}); err != nil {
		return WetSurfaceReceiptV3{}, err
	}
	if w.Support.Class == wetstep.UnderFixedShelf {
		if w.Demand != (WetDemandV3{}) || w.Stock.Column.IceKg != 0 || w.Stock.FloatingSnowKg != 0 {
			return WetSurfaceReceiptV3{}, fmt.Errorf("exposed demand or floating phase under fixed shelf")
		}
		j.seal.Exchange.Captured = j.observeExchange // no wet exchange under fixed shelf
		return j.seal, nil
	}
	base := seaice.Input{
		AirK: dry.SeaLevelAirK, FreezingK: seawaterFreezingMK / 1000.0,
		AirDensityKgM3: dry.SeaLevelAirPa / (airGas * dry.SeaLevelAirK), WindMS: dry.SurfaceWindMS,
		ShortwaveDownWM2: float64(dry.SurfaceSWMilliW) / 1000, LongwaveDownWM2: dry.MarineDownLWWM2,
	}
	for left := int64(v3MarinePeriods); left > 0; left-- {
		if err := j.interval(base, float64(w.Support.AreaM2), left); err != nil {
			return WetSurfaceReceiptV3{}, err
		}
	}
	var err error
	j.seal.AirSensibleJ, err = model.WideJFromBig(&j.air)
	if err != nil {
		return WetSurfaceReceiptV3{}, err
	}
	j.seal.Exchange = j.exchangeObservation()
	return j.seal, j.check()
}

func (j *wetJournalV3) exchangeObservation() WetExchangeTermsV3 {
	if !j.observeExchange {
		return WetExchangeTermsV3{}
	}
	out := WetExchangeTermsV3{Captured: true, IceAreaSeconds: j.iceAreaSeconds, OpenAreaSeconds: j.openAreaSeconds}
	for _, field := range [...]struct {
		value *big.Int
		dst   *model.WideJ
	}{{&j.airLW, &out.LWIntoAir}, {&j.airBulk, &out.SensibleIntoAir}, {&j.airEvap, &out.EvapSensibleIntoAir}, {&j.iceBulk, &out.IceSensibleIntoAir}} {
		var err error
		*field.dst, err = model.WideJFromBig(field.value)
		if err != nil {
			return WetExchangeTermsV3{}
		}
	}
	return out
}

func (j *wetJournalV3) interval(base seaice.Input, area float64, left int64) error {
	before := j.seal.Closing
	const seconds = model.SecondsPerDay / v3MarinePeriods
	window := OpenLiquidHeatWindowV3{StartSecond: model.SecondsPerDay - left*seconds, Seconds: seconds,
		FirstPostingIndex: len(j.seal.Posts)}
	d, err := dynamicsea.Diagnose(before.Column)
	if err != nil {
		return err
	}
	iceArea := min(area, float64(before.Column.IceKg)/v2FullIceKgM2)
	openArea := area - iceArea
	if iceArea > 0 {
		if j.observeExchange {
			j.iceBulk.Sub(&j.iceBulk, &j.airBulk)
			// The face covers min(area, kg/900) m². Each period is
			// exactly 10800 s, so no surface or time rounding is needed.
			const coverKg = int64(v2FullIceKgM2)
			if seconds%coverKg != 0 || j.support.AreaM2 > math.MaxInt64/model.SecondsPerDay {
				return fmt.Errorf("heat V3: cannot represent observed ice area seconds exactly")
			}
			j.iceAreaSeconds += min(j.support.AreaM2*coverKg, before.Column.IceKg) * (seconds / coverKg)
		}
		if err := j.iceContact(base, d, iceArea, left); err != nil {
			return err
		}
		if j.observeExchange {
			j.iceBulk.Add(&j.iceBulk, &j.airBulk)
		}
	}
	if openArea <= 0 || !d.HasLiquid {
		return j.detachedHeatWindow(before, window)
	}
	// Exposure is the opening geometry for both disjoint facets. Diagnose
	// the real remaining liquid after the covered facet, never its old 50 m
	// equivalent. New melt finance cannot increase today's opening E demand.
	remaining, err := dynamicsea.Diagnose(j.seal.Closing.Column)
	if err != nil {
		return err
	}
	if !remaining.HasLiquid {
		return j.detachedHeatWindow(before, window)
	}
	if j.observeExchange {
		const coverKg = int64(v2FullIceKgM2)
		j.openAreaSeconds += (j.support.AreaM2*coverKg - min(j.support.AreaM2*coverKg, before.Column.IceKg)) * (seconds / coverKg)
	}
	limit := int64(math.Floor(float64(before.Column.LiquidKg) * openArea / area))
	if err := j.liquidContact(base, remaining, openArea, left, limit, &window); err != nil {
		return err
	}
	return j.detachedHeatWindow(before, window)
}

func (j *wetJournalV3) detachedHeatWindow(before wetstep.NodeStock, window OpenLiquidHeatWindowV3) error {
	after := j.seal.Closing
	if !j.simpleSnow || j.support.Class != wetstep.CertifiedOpen ||
		before.DetachedSnowKg == 0 && after.DetachedSnowKg == 0 && j.seal.Opening.IcebergKg == 0 {
		return nil
	}
	maxCoverage := j.support.AreaM2 * int64(v2FullIceKgM2)
	window.EndPostingIndex = len(j.seal.Posts)
	window.CoveredBefore900, window.CoveredAfter900 = min(maxCoverage, before.Column.IceKg), min(maxCoverage, after.Column.IceKg)
	window.RealLiquidBeforeKg, window.RealLiquidAfterKg = before.Column.LiquidKg, after.Column.LiquidKg
	window.DetachedBeforeKg, window.DetachedAfterKg = before.DetachedSnowKg, after.DetachedSnowKg
	window.DetachedProvedBeforeKg = before.DetachedProvedKg
	window.DetachedPatchBeforeLo, window.DetachedPatchBeforeHi = before.DetachedPatchLo, before.DetachedPatchHi
	if window.RetainedHeatPostingID != "" {
		if window.EndPostingIndex <= window.FirstPostingIndex {
			return fmt.Errorf("heat V3: retained open heat has no posting in this interval")
		}
		j.seal.Posts[window.EndPostingIndex-1].SupportEvidenceID = openHeatEvidenceID(j.seal.Node, window.StartSecond)
	}
	if err := window.VerifyRetainedHeat(j.seal.Node, j.seal.Posts); err != nil {
		return err
	}
	j.seal.DetachedHeatWindows = append(j.seal.DetachedHeatWindows, window)
	return nil
}

func (j *wetJournalV3) liquidContact(in seaice.Input, d dynamicsea.Diagnostics, area float64, left, donorLimit int64, window *OpenLiquidHeatWindowV3) error {
	stock := j.seal.Closing
	in.WaterK, in.Albedo = d.LiquidK, seaAlbedo
	p := seaice.ReferenceParameters()
	request := min(donorLimit, stock.Column.LiquidKg, intervalDemand(j.remaining.LiquidKg, left))
	skinFloor := float64(minimumCoolingMK) / 1000
	atFloor := in
	atFloor.WaterK = skinFloor
	minFlux, err := seaice.Water(atFloor, p)
	if err != nil {
		return err
	}
	allowance := (d.LiquidK-skinFloor)*d.LiquidCapacityJPerK + minFlux.NetAtmosphericWM2()*area*j.seconds
	paid := massWithinGrant(request, allowance, model.VaporizationJPerKg)
	// Backward-Euler surface enthalpy on the opening exposed facet. Enthalpy
	// has three branches: liquid, isothermal freeze, and the residual finite
	// phase after the opening freeze reserve is exhausted. The phase mask
	// and albedo are refreshed at the next subinterval, not within a root.
	energy := func(k float64) float64 {
		in.WaterK = k
		flux, _ := seaice.Water(in, p)
		return flux.NetAtmosphericWM2()*area*j.seconds - float64(paid)*float64(model.VaporizationJPerKg)
	}
	if paid == stock.Column.LiquidKg && energy(in.FreezingK) < 0 {
		// Evaporating the final unit would leave no material to pay the
		// simultaneous freezing/cooling deficit. Reject that actual unit;
		// its request stays on this facet; the remaining pool can freeze.
		paid--
	}
	if err := j.withdraw(paid, wetLiquid); err != nil {
		return err
	}
	current := j.seal.Closing.Column
	freezeLimit := min(current.LiquidKg, donorLimit)
	starting := floatJoulesV3(current.LiquidSensibleJ)
	liquidCapacity := float64(current.LiquidKg) * freesurface.SensibleCpJPerKgK
	liquidAtFreeze := (in.FreezingK - freshwaterFreezingMK/1000.0) * liquidCapacity
	phase, err := dynamicsea.PhaseAtMK(freezeLimit, seawaterFreezingMK)
	if err != nil {
		return err
	}
	lastAtFreeze := liquidAtFreeze - floatJoulesV3(phase.FusionDifferenceJ)
	want := starting + energy(in.FreezingK)
	temperature := in.FreezingK
	if want > liquidAtFreeze {
		temperature, err = rootWetV3(in.FreezingK, max(d.LiquidK, in.AirK, 400), func(k float64) float64 {
			return liquidAtFreeze + liquidCapacity*(k-in.FreezingK) - starting - energy(k)
		})
	} else if want < lastAtFreeze {
		capacity := float64(current.LiquidKg-freezeLimit) * freesurface.SensibleCpJPerKgK
		if freezeLimit == current.LiquidKg {
			capacity = float64(freezeLimit) * dynamicsea.IceCpJPerKgK
		}
		temperature, err = rootWetV3(1e-6, in.FreezingK, func(k float64) float64 {
			return lastAtFreeze + capacity*(k-in.FreezingK) - starting - energy(k)
		})
	}
	if err != nil {
		return err
	}
	in.WaterK = temperature
	flux, err := seaice.Water(in, p)
	if err != nil {
		return err
	}
	j.seal.LiquidSkinMK = int32(math.Round(in.WaterK * 1000))
	q, err := j.flux(flux, area, paid, model.VaporizationJPerKg)
	if err != nil {
		return err
	}
	if current.LiquidKg == 0 {
		// The carrier fully vaporized in this interval. The root is the
		// enthalpy of an empty bath; transfer only its whole-J residue with
		// the departing parcel, never store it in a zero-mass liquid pool.
		return j.returnResidual(q)
	}
	day, err := dynamicsea.ForceLiquidAndFreeze(current, q, seawaterFreezingMK, freezeLimit)
	if err != nil {
		return err
	}
	first := len(j.seal.Posts)
	if err := j.phase(day.State, day.FrozenKg, 0); err != nil {
		return err
	}
	if j.simpleSnow && j.support.Class == wetstep.CertifiedOpen && day.FrozenKg == 0 && day.State.LiquidKg > 0 &&
		q.High >= 0 && q != (model.WideJ{}) {
		if len(j.seal.Posts) != first+1 || j.seal.Posts[first].Kind != wetstep.HeatOnly || j.seal.Posts[first].LiquidSensibleJ != q {
			return fmt.Errorf("heat V3: retained open heat lacks its actual liquid-phase posting")
		}
		window.RetainedOpenHeatJ, window.RetainedHeatPostingID = q, j.seal.Posts[first].ReceiptID
	}
	return nil
}

func rootWetV3(low, high float64, residual func(float64) float64) (float64, error) {
	if residual(low) > 0 {
		return 0, fmt.Errorf("wet thermal balance has no positive-temperature root")
	}
	for residual(high) < 0 {
		high *= 2
		if high > 1600 {
			return 0, fmt.Errorf("wet thermal balance exceeds supported temperatures")
		}
	}
	for range 45 {
		mid := (low + high) / 2
		if residual(mid) < 0 {
			low = mid
		} else {
			high = mid
		}
	}
	return (low + high) / 2, nil
}

// iceContact uses a zero-layer skin and thin-snow thermal resistance. Bulk
// solid enthalpy is independent of that skin and travels with real parcels.
// The interface never borrows newly frozen mass to fund a simultaneous melt.
func (j *wetJournalV3) iceContact(in seaice.Input, d dynamicsea.Diagnostics, area float64, left int64) error {
	const snowDensityKgM3 = 330 // CICE/Icepack reference, not a reconstructed LGM density.
	c := j.seal.Closing
	openingLiquidKg := c.Column.LiquidKg
	p := seaice.ReferenceParameters()
	in.WaterK, in.Albedo = d.LiquidK, seaIceAlbedo
	in.IceThicknessM = float64(c.Column.IceKg) / (917 * area)
	in.SnowThicknessM = float64(c.FloatingSnowKg) / (snowDensityKgM3 * area)
	if c.FloatingSnowKg != 0 {
		in.Albedo = snowAlbedo
	}
	if d.HasLiquid {
		in.OceanUpWM2 = v2IceWaterDrag * (d.LiquidK - in.FreezingK) / (1 + v2IceWaterDrag*area*j.seconds/d.LiquidCapacityJPerK)
	} else {
		// No liquid interface: feed the actual bulk ice temperature to the
		// conductive skin and do not perform a basal phase conversion.
		in.WaterK, in.FreezingK = d.IceK, d.IceK
	}
	floor := float64(minimumCoolingMK) / 1000
	resistance := in.IceThicknessM/p.IceConductivityWMK + in.SnowThicknessM/p.SnowConductivityWMK
	limit := (1-in.Albedo)*in.ShortwaveDownWM2 + p.IceEmissivity*(in.LongwaveDownWM2-blackbody(floor))
	limit += (in.AirK-floor)*in.AirDensityKgM3*p.AirCpJPerKgK*p.BulkTransfer*in.WindMS + (in.FreezingK-floor)/resistance
	const cost int64 = model.FusionJPerKg + model.VaporizationJPerKg
	snowE := massWithinGrant(min(c.FloatingSnowKg, intervalDemand(j.remaining.SnowKg, left)), limit*area*j.seconds, cost)
	iceE := int64(0)
	if snowE == c.FloatingSnowKg {
		iceE = massWithinGrant(min(c.Column.IceKg, intervalDemand(j.remaining.IceKg, left)), limit*area*j.seconds-float64(snowE)*float64(cost), cost)
	}
	in.LatentUpWM2 = (float64(snowE) + float64(iceE)) * float64(cost) / (area * j.seconds)
	flux, err := seaice.Ice(in, p)
	if err != nil {
		return err
	}
	j.seal.IceSkinMK = int32(math.Round(flux.SkinK * 1000))
	q, err := j.flux(flux, area, snowE+iceE, cost)
	if err != nil {
		return err
	}
	if err := j.withdraw(snowE, wetSnow); err != nil {
		return err
	}
	if err := j.withdraw(iceE, wetIce); err != nil {
		return err
	}
	top, err := j.quoteJ(flux.SurfaceMeltWM2, area)
	if err != nil {
		return err
	}
	topUsed, err := j.topMelt(top)
	if err != nil {
		return err
	}
	remaining := new(big.Int).Sub(q.BigInt(), topUsed.BigInt())
	if d.HasLiquid && j.seal.Closing.Column.IceKg > 0 {
		bottom, err := j.quoteJ(flux.BasalFreezeWM2, area)
		if err != nil {
			return err
		}
		c := j.seal.Closing
		var phase dynamicsea.InterfaceResult
		if bottom.High < 0 {
			// Historical identities preserve their final-support rule. Simple
			// flotation detaches the unsupported snow when this phase pays.
			available := c.Column.IceKg
			if c.FloatingSnowKg > 0 && !j.simpleSnow {
				available--
			}
			grant, err := model.NegateWideJ(bottom)
			if err != nil {
				return err
			}
			phase, err = dynamicsea.MeltWithSurfaceHeat(c.Column, grant, available, seawaterFreezingMK)
			if err != nil {
				return err
			}
			if err := j.phase(phase.State, 0, phase.PhaseKg); err != nil {
				return err
			}
		} else {
			// Liquid created by top melt is not an opening basal reserve.
			phase, err = dynamicsea.FreezeWithSurfaceCooling(c.Column, bottom, min(c.Column.LiquidKg, openingLiquidKg), seawaterFreezingMK)
			if err != nil {
				return err
			}
			if err := j.phase(phase.State, phase.PhaseKg, 0); err != nil {
				return err
			}
		}
		remaining.Sub(remaining, phase.BoundaryJ.BigInt())
	}
	residue, err := model.WideJFromBig(remaining)
	if err != nil {
		return err
	}
	return j.storeResidual(residue)
}

func (j *wetJournalV3) topMelt(grant model.WideJ) (model.WideJ, error) {
	if grant == (model.WideJ{}) {
		return grant, nil
	}
	var used model.WideJ
	c := j.seal.Closing
	if c.FloatingSnowKg > 0 {
		snow := dynamicsea.Column{LiquidKg: c.Column.LiquidKg, LiquidSensibleJ: c.Column.LiquidSensibleJ,
			IceKg: c.FloatingSnowKg, IceSensibleJ: c.FloatingSnowSensibleJ}
		m, err := dynamicsea.MeltWithSurfaceHeat(snow, grant, c.FloatingSnowKg, freshwaterFreezingMK)
		if err != nil {
			return used, err
		}
		if m.PhaseKg > 0 {
			c.Column.LiquidKg, c.Column.LiquidSensibleJ = m.State.LiquidKg, m.State.LiquidSensibleJ
			c.FloatingSnowKg, c.FloatingSnowSensibleJ = m.State.IceKg, m.State.IceSensibleJ
			if err := j.post(wetstep.FloatingSnowMelt, c); err != nil {
				return used, err
			}
			j.seal.SnowMeltKg += m.PhaseKg
		}
		grant, used = m.UnusedJ, m.UsedJ
	}
	if c.FloatingSnowKg == 0 && c.Column.IceKg > 0 && grant != (model.WideJ{}) {
		m, err := dynamicsea.MeltWithSurfaceHeat(c.Column, grant, c.Column.IceKg, freshwaterFreezingMK)
		if err != nil {
			return used, err
		}
		if err := j.phase(m.State, 0, m.PhaseKg); err != nil {
			return used, err
		}
		return model.AddWideJ(used, m.UsedJ)
	}
	return used, nil
}

func intervalDemand(kg, intervals int64) int64 {
	return kg/intervals + min(1, kg%intervals)
}

func massWithinGrant(request int64, joules float64, cost int64) int64 {
	if joules <= 0 || request <= 0 {
		return 0
	}
	if float64(request)*float64(cost) <= joules {
		return request
	}
	return int64(joules / float64(cost))
}
