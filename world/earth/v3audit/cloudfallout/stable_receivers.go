package cloudfalloutaudit

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	flow "github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	base "github.com/origin-realm/origin/world/earth/v3audit"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func (f *stableFullAuditor) receivers(before flow.State, t flow.FullTrace) (base.CloudStableContext, fullSums, error) {
	var totals fullSums
	n := len(f.binding.Layout.Cells)
	r := t.Receivers
	ctx := base.CloudStableContext{CloudAuditContext: base.CloudAuditContext{Residual: make([][]water.WaterV3SiteDemand, n), BarePrior: make(map[int]water.DryStateV3), FixedPrior: make(map[int]water.IceSupportStockV3), SharedWarmCap: make(map[int]model.WideJ), LocalOpeningQuote: r.LocalQuote, PostCloudQuote: r.PrefixPreview, CloudRunoff: r.CloudRunoff, OrdinaryRunoff: r.OrdinaryRunoff, MergedRunoff: r.MergedRunoff, VerifyWet: nil}, SimpleContacts: slices.Clone(r.SimpleContacts)}
	bad := func(s string) (base.CloudStableContext, fullSums, error) {
		return ctx, totals, fmt.Errorf("C full audit: %s", s)
	}
	if len(t.CoreState.Dry) != n || len(t.OriginalSeam.Core.Dry) != n || len(t.Core.Prepared.Dry) != n || len(t.Core.Prepared.DryEvap) != n || len(t.Core.Prepared.Requests) != n || len(t.Core.Air.Air) != n || len(t.Core.Air.VaporKg) != n || len(t.Core.Prepared.IceEvap) != len(f.ice) || len(r.LocalQuote.Nodes) != len(f.wetSupports) {
		return bad("actual source-E/air/receiver scope incomplete")
	}
	if !reflect.DeepEqual(r.OpeningWet, before.Core.Wet) || !reflect.DeepEqual(r.LocalQuote, t.Core.LocalQuote) || !reflect.DeepEqual(r.FinalWet, t.Core.Wet) || !reflect.DeepEqual(r.Submitted, t.Core.SubmittedPosts) || !reflect.DeepEqual(r.PhaseWindows, t.Core.Plan.Phases) || !reflect.DeepEqual(t.OriginalSeam.Core.Wet, before.Core.Wet) || !slices.Equal(t.OriginalSeam.Core.Runoff, before.Core.Runoff) || !slices.Equal(t.OriginalSeam.Core.Ice, before.Core.Ice) {
		return bad("real pristine/paid opening/final wet or original pre-P cut was changed")
	}
	for i, d := range t.OriginalSeam.Core.Dry {
		p := t.Core.Prepared.Dry[i]
		if d.Heat.Air != t.Core.Air.Air[i] || d.VaporKg != t.Core.Air.VaporKg[i] || d.Heat.Land != p.Heat.Land || d.Heat.FixedIce != p.Heat.FixedIce || d.Water != p.Water || d.Flora != p.Flora {
			return bad("cloud source was not the actual post-E/post-air pre-P state")
		}
	}
	byCell := make([][]v3.SurfaceSite, n)
	byID := make(map[int]v3.SurfaceSite, len(f.binding.Sites))
	for _, s := range f.binding.Sites {
		byCell[s.Cell] = append(byCell[s.Cell], s)
		byID[s.ID] = s
	}
	auth := make([]Authorization, n)
	proofs := make([][]MaterialProof, n)
	offers := make(map[int]cloudlanding.Offer, len(byID))
	for cell, c := range f.binding.Layout.Cells {
		fall := t.Cells[cell].Fall
		column := f.binding.Columns[cell]
		o := fall.Opening
		if err := CheckSourceOpening(o, OpeningEvidence{Cut: t.OpeningCut, Geometry: column.Geometry, DryMassKg: column.DryMassKg, LandAreaM2: c.LandAreaM2(), OldLiquidKg: before.Clouds[cell].LiquidKg, OldIceKg: before.Clouds[cell].IceKg, Carry: before.Carry[cell], SeamAir: t.Core.Air.Air[cell], SeamVaporKg: t.Core.Air.VaporKg[cell]}); err != nil {
			return ctx, totals, err
		}
		forecast, err := CheckSchedule(o, before.Identity.Enabled, fall.Schedule)
		if err != nil {
			return ctx, totals, err
		}
		if len(fall.Offers) != len(byCell[cell]) {
			return bad("finite offer site census differs from original assets")
		}
		extras := make(map[int]ExtraPolicy)
		shares := make([]SiteShare, len(fall.Offers))
		for k, x := range fall.Offers {
			s := byCell[cell][k]
			if x.Site != s || x.SiteID != "Bsite/"+strconv.Itoa(s.ID) || x.LiquidCeilingKg != min(x.ScheduledLiquidKg, x.Original.RainKg) || x.IceCeilingKg != min(x.ScheduledIceKg, x.Original.SnowKg) {
				return bad("original finite offer/site or same-phase ceiling changed")
			}
			extra := ExtraPolicy{}
			if s.Kind == "bare" {
				extra = ExtraPolicy{before.Identity.BareExtraLiquid, before.Identity.BareExtraIce}
			} else if s.Kind == "grounded-ice" {
				extra = ExtraPolicy{before.Identity.GroundedExtraLiquid, before.Identity.GroundedExtraIce}
			} else if s.Kind == "wet" {
				extra = ExtraPolicy{before.Identity.WetExtraLiquid, before.Identity.WetExtraIce}
			} else if s.Kind == "fixed-shelf" {
				extra = ExtraPolicy{before.Identity.ShelfExtraLiquid, before.Identity.ShelfExtraIce}
			}
			extras[s.ID] = extra
			offer := cloudlanding.Offer{OpeningCut: t.OpeningCut, ScheduleID: fall.Schedule.ID, SiteID: x.SiteID, SurfaceID: s.ID, Cell: cell, AreaM2: s.AreaM2, Due: cloudlanding.Phases{LiquidKg: x.ScheduledLiquidKg, IceKg: x.ScheduledIceKg}, Request: cloudlanding.Phases{LiquidKg: x.Original.RainKg, IceKg: x.Original.SnowKg}, ExtraLiquid: extra.Liquid, ExtraIce: extra.Ice}
			shares[k] = SiteShare{Site: s, Original: x.Original, Offer: offer}
			offers[s.ID] = offer
		}
		a, err := CheckPartition(cell, c, t.Forcing[cell], before.Core.Dry[cell].Water.Carry, t.Core.Prepared.Requests[cell], forecast, byCell[cell], extras, shares)
		if err != nil {
			return ctx, totals, err
		}
		auth[cell] = a
	}

	var expectedCloud []runoff.RunoffInput
	materialBare := make(map[int]flow.MaterialBareTrace)
	for _, b := range r.MaterialBare {
		s, ok := byID[b.Offer.SurfaceID]
		if !ok || s.Kind != "bare" || b.Offer != offers[s.ID] {
			return bad("material bare actual receiver lost original source/offer")
		}
		if _, ok := materialBare[s.ID]; ok {
			return bad("material bare receiver repeated")
		}
		materialBare[s.ID] = b
	}
	bareSeen := map[int]bool{}
	for cell, pc := range t.Cells {
		for _, x := range pc.Fall.Landings {
			s, ok := byID[x.Site.ID]
			if !ok || s.Kind != "bare" || s.Cell != cell || x.Site != s || x.SiteID != offers[s.ID].SiteID || x.OpeningCut != t.OpeningCut || x.ScheduleID != offers[s.ID].ScheduleID || bareSeen[s.ID] {
				return bad("stable local bare source/cut/identity missing, duplicated or mistyped")
			}
			bareSeen[s.ID] = true
			o := offers[s.ID]
			b, ok := materialBare[s.ID]
			if !ok {
				return bad("actual bare per-phase native receiving proof missing")
			}
			prior := t.Core.Prepared.DryEvap[cell].Stock
			consumed, ok := r.BareConsumed[s.ID]
			if !ok || consumed != b.Consumed {
				return bad("actual ordinary bare consumed cut differs")
			}
			origin := runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}
			area, _ := f.core.CloudSourceArea(origin)
			intake, err := stableIntake(r.CloudRunoff, origin)
			if err != nil {
				return ctx, totals, err
			}
			p, err := checkStableBareTrace(o, prior, area, b, intake)
			if err != nil {
				return ctx, totals, err
			}
			if x.Before != prior || x.Applied != b.Application.Applied || x.ReceiptID != p.endpoint.ReceiptID || x.AcceptedLiquidKg != p.paid.LiquidKg || x.AcceptedIceKg != p.paid.IceKg || x.PhaseIntoReceiverJ != b.Actual.PhaseIntoReceiverJ || (p.paid == (cloudlanding.Phases{}) && x.BlockedReason == "") {
				return bad("bare public phase receipt differs from exact actual receiver proof")
			}
			proofs[cell] = append(proofs[cell], p)
			expectedCloud = append(expectedCloud, intake...)
			ctx.BarePrior[cell] = consumed
		}
	}
	if len(materialBare) != len(bareSeen) {
		return bad("extra material bare native receiver row")
	}
	var wetInputs []WetLandingInput
	wetRows := make(map[int]flow.WetReceiverTrace)
	for _, w := range r.Wet {
		s, ok := byID[w.Offer.SurfaceID]
		if !ok || s.Kind != "wet" || s.WetNode != w.Node || w.Node < 0 || w.Node >= len(f.wetSupports) || w.Offer != offers[s.ID] || w.Support != f.wetSupports[w.Node] || w.PostEStock != r.LocalQuote.Nodes[w.Node] {
			return bad("wet receiver differs from actual immutable site or post-E stock")
		}
		if _, ok := wetRows[s.ID]; ok {
			return bad("wet receiver repeated")
		}
		wetRows[s.ID] = w
		wetInputs = append(wetInputs, WetLandingInput{Offer: w.Offer, Node: w.Node, Support: w.Support, CloudPosts: w.Posts})
	}
	checks := WetChecks{Opening: f.simple.CheckQuoteSimple, Final: func(b wetstep.State, p []wetstep.Posting, w []wetstep.PhaseWindow, z wetstep.Result) error {
		_, err := f.simple.CheckWetSimple(b, p, w, r.SimpleContacts, z, 86400)
		return err
	}}
	wp, err := checkStableWetBatch(checks, t.OpeningCut, before.Core.Wet, t.Core.Prepared.LocalPosts, r.LocalQuote, r.PrefixPreview, wetInputs, r.Submitted, r.PhaseWindows, r.FinalWet)
	if err != nil {
		return ctx, totals, err
	}
	ctx.CloudWetPosts = nil
	for _, w := range wetInputs {
		ctx.CloudWetPosts = append(ctx.CloudWetPosts, w.CloudPosts...)
	}
	prefix := append(slices.Clone(t.Core.Prepared.LocalPosts), ctx.CloudWetPosts...)
	if !slices.Equal(prefix, r.Prefix) {
		return bad("recorded Simple cloud prefix differs from actual original typed posts")
	}
	for _, p := range wp {
		w := wetRows[p.offer.SurfaceID]
		if err := checkConfirmation(p, w.Actual.Confirmation); err != nil {
			return ctx, totals, err
		}
		if err := checkConfirmation(p, w.Preview.Confirmation); err != nil {
			return ctx, totals, err
		}
		shared := w.Support.Class == wetstep.CertifiedOpen && w.PostEStock.Column.LiquidKg > 0
		if w.SharedWindow != shared || w.ReservedMeltJ != p.wetReservedJ || w.RemainingWarmJ != p.wetRemainingJ || w.OrdinarySnowCostJ != p.ordinarySnowJ {
			return bad(fmt.Sprintf("same-node actual old/ordinary snow evidence differs cell=%d site=%d node=%d class=%v shared=%v/%v reserve=%v/%v left=%v/%v actualOrdinary=%v/%v", p.offer.Cell, p.offer.SurfaceID, w.Node, w.Support.Class, w.SharedWindow, shared, w.ReservedMeltJ, p.wetReservedJ, w.RemainingWarmJ, p.wetRemainingJ, w.OrdinarySnowCostJ, p.ordinarySnowJ))
		}
		if shared {
			ctx.SharedWarmCap[w.Node] = p.wetRemainingJ
		}
		proofs[p.offer.Cell] = append(proofs[p.offer.Cell], p)
	}
	fixedSeen := map[int]bool{}
	for _, x := range r.Shelf {
		s, ok := byID[x.Offer.SurfaceID]
		index, found := f.iceAt[s.SourceID]
		if !ok || !found || s.Kind != "fixed-shelf" || x.Offer != offers[s.ID] || !reflect.DeepEqual(x.Support, f.ice[index]) || x.PostEStock != t.Core.Prepared.IceEvap[index].Stock || fixedSeen[s.ID] {
			return bad("shelf receiver borrowed/duplicated another actual fixed source")
		}
		fixedSeen[s.ID] = true
		consumed, ok := r.FixedConsumed[x.Support.ID]
		if !ok || consumed != x.Consumed {
			return bad("actual ordinary shelf consumed cut missing")
		}
		origin := runoff.RunoffOrigin{CellID: s.Cell, Surface: runoff.ShelfTopSurface, IceSupportID: s.SourceID}
		area, _ := f.core.CloudSourceArea(origin)
		intake, err := stableIntake(r.CloudRunoff, origin)
		if err != nil {
			return ctx, totals, err
		}
		p, err := checkStableFixedTrace(x.Offer, x.Support, x.PostEStock, x.Consumed, area, x.Application, x.Preview, x.Actual, x.Receipts, intake, false)
		if err != nil {
			return ctx, totals, err
		}
		proofs[s.Cell] = append(proofs[s.Cell], p)
		expectedCloud = append(expectedCloud, intake...)
	}
	for _, x := range r.Grounded {
		s, ok := byID[x.Offer.SurfaceID]
		index, found := f.iceAt[s.SourceID]
		if !ok || !found || s.Kind != "grounded-ice" || x.Offer != offers[s.ID] || !reflect.DeepEqual(x.Support, f.ice[index]) || x.PostEStock != t.Core.Prepared.IceEvap[index].Stock || fixedSeen[s.ID] {
			return bad("grounded receiver borrowed/duplicated another actual fixed source")
		}
		fixedSeen[s.ID] = true
		consumed, ok := r.FixedConsumed[x.Support.ID]
		if !ok || consumed != x.Consumed {
			return bad("actual ordinary grounded consumed cut missing")
		}
		origin := runoff.RunoffOrigin{CellID: s.Cell, Surface: runoff.GroundedIceSurface, IceSupportID: s.SourceID}
		area, _ := f.core.CloudSourceArea(origin)
		intake, err := stableIntake(r.CloudRunoff, origin)
		if err != nil {
			return ctx, totals, err
		}
		p, err := checkStableFixedTrace(x.Offer, x.Support, x.PostEStock, x.Consumed, area, x.Application, x.Preview, x.Actual, x.Receipts, intake, true)
		if err != nil {
			return ctx, totals, err
		}
		proofs[s.Cell] = append(proofs[s.Cell], p)
		expectedCloud = append(expectedCloud, intake...)
	}
	for _, s := range f.binding.Sites {
		switch s.Kind {
		case "bare":
			if !bareSeen[s.ID] {
				return bad("actual stable bare receiver omitted")
			}
		case "wet":
			if _, ok := wetRows[s.ID]; !ok {
				return bad("actual stable wet receiver omitted")
			}
		case "fixed-shelf", "grounded-ice":
			if !fixedSeen[s.ID] {
				return bad("actual stable fixed receiver omitted")
			}
		}
	}
	if len(r.BareConsumed) != len(bareSeen) || len(r.FixedConsumed) != len(f.ice) || len(t.Core.Plan.IcePrior) != len(f.ice) {
		return bad("ordinary actual consumed bare/fixed source set incomplete or has extras")
	}
	for i, s := range f.ice {
		p, ok := r.FixedConsumed[s.ID]
		if !ok || t.Core.Plan.IcePrior[i] != p {
			return bad("actual fixed phase kernel consumed a different same-cut source stock")
		}
		ctx.FixedPrior[s.ID] = p
	}
	for _, in := range r.CloudRunoff {
		if in.Parcel.SensibleJ != (model.WideJ{}) {
			return bad("0C cloud runoff acquired an unpaired sensible heat source")
		}
	}
	wantCloud, err := base.CloudMergeInputs(nil, expectedCloud)
	if err != nil {
		return ctx, totals, err
	}
	actualCloud, err := base.CloudMergeInputs(nil, r.CloudRunoff)
	if err != nil {
		return ctx, totals, err
	}
	if !slices.Equal(wantCloud, actualCloud) {
		return bad("actual cloud runoff differs from exact bare overflow/grounded/shelf source inputs")
	}
	for cell, a := range auth {
		fall := t.Cells[cell].Fall
		if err := CheckSettlement(a, proofs[cell], fall.Receipt, fall.Settled); err != nil {
			return ctx, totals, err
		}
		totals.liquid.Add(&totals.liquid, num(fall.Settled.AcceptedLiquidKg))
		totals.ice.Add(&totals.ice, num(fall.Settled.AcceptedIceKg))
		for k, s := range byCell[cell] {
			p := fall.Settled.Sites[k]
			raw := a.raw[p.SiteID]
			q := model.WaterV2Demand{RainKg: raw.RainKg - p.RainCreditKg, SnowKg: raw.SnowKg - p.SnowCreditKg, DewKg: raw.DewKg}
			ctx.Residual[cell] = append(ctx.Residual[cell], water.WaterV3SiteDemand{SiteID: s.ID, Requested: q})
			totals.creditRain.Add(&totals.creditRain, num(p.RainCreditKg))
			totals.creditSnow.Add(&totals.creditSnow, num(p.SnowCreditKg))
			totals.extraLiquid.Add(&totals.extraLiquid, num(p.ExtraLiquidKg))
			totals.extraIce.Add(&totals.extraIce, num(p.ExtraIceKg))
		}
	}
	ctx.CloudLiquidKg = totals.liquid.String()
	ctx.CloudIceKg = totals.ice.String()
	return ctx, totals, nil
}

func stableIntake(all []runoff.RunoffInput, origin runoff.RunoffOrigin) ([]runoff.RunoffInput, error) {
	var out []runoff.RunoffInput
	for _, p := range all {
		if p.From == origin {
			out = append(out, p)
		}
	}
	return base.CloudMergeInputs(nil, out)
}

func checkStableBareTrace(o cloudlanding.Offer, prior water.DryStateV3, area int64, b flow.MaterialBareTrace, intake []runoff.RunoffInput) (MaterialProof, error) {
	stage, in, posts, err := stableBarePlan(o, prior, area)
	if err != nil {
		return MaterialProof{}, err
	}
	if b.Application.Before != prior || b.Application.Applied != stage || b.Application.Runoff != in || !slices.Equal(b.Application.Postings, posts) {
		return MaterialProof{}, fmt.Errorf("C stable audit: real bare plan did not use exact post-E stock/soil/terrain capability")
	}
	all := make([]cloudlanding.BareReceipt, len(posts))
	for i, p := range posts {
		all[i] = cloudlanding.BareReceipt{BarePosting: p, Accepted: true}
	}
	var planIntake []runoff.RunoffInput
	if in.Parcel.Kg > 0 {
		planIntake = []runoff.RunoffInput{in}
	}
	planProof, err := CheckBareStable(o, prior, stage.Stock, area, all, planIntake)
	if err != nil {
		return MaterialProof{}, err
	}
	if err := checkConfirmation(planProof, b.Preview.Confirmation); err != nil {
		return MaterialProof{}, err
	}
	p, err := CheckBareStable(o, prior, b.Consumed, area, b.Receipts, intake)
	if err != nil {
		return MaterialProof{}, err
	}
	if err := checkConfirmation(p, b.Actual.Confirmation); err != nil {
		return MaterialProof{}, err
	}
	if err := checkConfirmation(p, b.Preview.Confirmation); err != nil {
		return MaterialProof{}, fmt.Errorf("C stable audit: actual bare material changed after source reservation: %w", err)
	}
	if !slices.Equal(b.Preview.Receipts, all) || b.Preview.Application.Before != prior || b.Preview.Application.Applied != stage || b.Preview.Application.Runoff != in || !slices.Equal(b.Preview.Application.Postings, posts) || !slices.Equal(b.Actual.Receipts, b.Receipts) || b.Actual.Application.Before != prior || b.Actual.Application.Applied != stage || b.Actual.Application.Runoff != in || !slices.Equal(b.Actual.Application.Postings, posts) {
		return MaterialProof{}, fmt.Errorf("C stable audit: bare actual/preview typed record changed real material endpoint")
	}
	return p, nil
}

func checkStableFixedTrace(o cloudlanding.Offer, s water.IceSupport, prior, consumed water.IceSupportStockV3, area int64, app cloudlanding.ShelfApplication, preview, actual cloudlanding.ShelfResult, receipts []cloudlanding.ShelfReceipt, intake []runoff.RunoffInput, grounded bool) (MaterialProof, error) {
	plan, err := deriveStableFixed(o, s, prior, area, grounded)
	if err != nil {
		return MaterialProof{}, err
	}
	if app.Before != prior || app.IceWithActualSnow != plan.staged || !slices.Equal(app.Postings, plan.posts) {
		return MaterialProof{}, fmt.Errorf("C stable audit: fixed actual plan lost original source/phase/groups")
	}
	all := make([]cloudlanding.ShelfReceipt, len(plan.posts))
	var rain int64
	for i, p := range plan.posts {
		all[i] = cloudlanding.ShelfReceipt{ShelfPosting: p, Accepted: true}
		rain += p.Rain.Parcel.Kg
	}
	var planIntake []runoff.RunoffInput
	if rain > 0 {
		planIntake = []runoff.RunoffInput{{From: plan.origin, Parcel: runoff.Liquid{Kg: rain}}}
	}
	planProof, err := CheckFixedStable(o, s, prior, plan.staged, area, all, planIntake, grounded)
	if err != nil {
		return MaterialProof{}, err
	}
	if err := checkConfirmation(planProof, preview.Confirmation); err != nil {
		return MaterialProof{}, err
	}
	p, err := CheckFixedStable(o, s, prior, consumed, area, receipts, intake, grounded)
	if err != nil {
		return MaterialProof{}, err
	}
	if err := checkConfirmation(p, actual.Confirmation); err != nil {
		return MaterialProof{}, err
	}
	if err := checkConfirmation(p, preview.Confirmation); err != nil {
		return MaterialProof{}, fmt.Errorf("C stable audit: actual fixed material changed after source reservation: %w", err)
	}
	if !slices.Equal(preview.Receipts, all) || preview.Application.Before != prior || preview.Application.IceWithActualSnow != plan.staged || !slices.Equal(preview.Application.Postings, plan.posts) || !slices.Equal(actual.Receipts, receipts) || actual.Application.Before != prior || actual.Application.IceWithActualSnow != consumed || !slices.Equal(actual.Application.Postings, plan.posts) {
		return MaterialProof{}, fmt.Errorf("C stable audit: fixed actual/preview typed record changed true material endpoint")
	}
	return p, nil
}
