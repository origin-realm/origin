package cloudfallout

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

type wetReceiver struct {
	cell  int
	offer SiteOffer
	plan  cloudlanding.WetPlan
	trace WetReceiverTrace
}
type shelfReceiver struct {
	cell, index int
	offer       SiteOffer
	plan        cloudlanding.ShelfPlan
	trace       ShelfReceiverTrace
}

type FullPreflight struct {
	cfg          FullBinding
	applied      Applied // provisional only; valid remains false until final confirmation
	wet          []wetReceiver
	shelf        []shelfReceiver
	grounded     []groundedReceiver
	materialBare []materialBareReceiver
	input        v3.CloudFalloutPlanInput
	trace        FullReceiverTrace
}

// PrepareFull is a revocable receiving preflight within a single unpublished
// candidate. It never returns an authoritative wet state or native ACK.
func PrepareFull(p Plan, cfg FullBinding) (*FullPreflight, error) {
	if !p.valid || !isFullLandingPolicy(p.opening.Identity.LandingPolicyID) || cfg.Wet == nil || !hasBoundWetVerifier(cfg, p.seam.Core.Wet.Scheme) || !reflect.DeepEqual(cfg.Base, p.binding) || len(cfg.WetSupports) != len(p.seam.Core.Wet.Nodes) || len(cfg.IceSupports) != len(p.seam.Prepared.IceEvap) {
		return nil, fmt.Errorf("C full fallout: missing same solver, supports or independent wet-state verifier")
	}
	seed, materialBare, err := seedForFull(p, cfg)
	if err != nil {
		return nil, err
	}
	seed.valid = false
	f := &FullPreflight{cfg: cfg, applied: seed, materialBare: materialBare, input: v3.CloudFalloutPlanInput{Requests: make(map[int]model.WaterV2Demand), BarePrior: make(map[int]water.DryStateV3), FixedPrior: make(map[int]water.IceSupportStockV3), WetPrior: make(map[int]wetstep.NodeStock), WetWarmCap: make(map[int]model.WideJ)}}
	f.trace.OpeningWet = cloneWet(p.seam.Core.Wet)
	f.trace.LocalQuote, err = cfg.Wet.QuoteSources(cloneWet(p.seam.Core.Wet), slices.Clone(p.seam.Prepared.LocalPosts))
	if err != nil {
		return nil, err
	}
	if len(f.trace.LocalQuote.Nodes) != len(p.seam.Core.Wet.Nodes) {
		return nil, fmt.Errorf("C full fallout: incomplete original wet source preview")
	}
	if err := checkExactPosts(p.seam.Prepared.LocalPosts, f.trace.LocalQuote.Postings); err != nil {
		return nil, err
	}
	for _, r := range f.trace.LocalQuote.Postings {
		if !r.Accepted {
			return nil, fmt.Errorf("C full fallout: original local E/phase was not actually affordable")
		}
	}
	cloudPosts := []wetstep.Posting{}
	usedWet := make(map[int]bool)
	bySupport := make(map[int]int)
	for i, s := range cfg.IceSupports {
		if _, ok := bySupport[s.ID]; ok {
			return nil, fmt.Errorf("C full fallout: duplicate fixed support")
		}
		bySupport[s.ID] = i
	}
	for cell, t := range seed.cells {
		localReceipts := []LandingReceipt{}
		for _, r := range t.Landings {
			if r.Site.Kind == "bare" {
				localReceipts = append(localReceipts, r)
				f.input.BarePrior[r.Site.ID] = seed.core.Dry[cell].Water
			}
			if r.Site.Kind == "grounded-ice" && !isGroundedLandingPolicy(p.opening.Identity.LandingPolicyID) {
				r.BlockedReason = "no implemented same-source grounded-ice cloud receiver; finite share remains cloud"
				localReceipts = append(localReceipts, r)
			}
		}
		f.applied.cells[cell].Landings = localReceipts
		for _, offer := range t.Offers {
			o := cloudlanding.Offer{OpeningCut: p.seam.OpeningCut, ScheduleID: t.Schedule.ID, SiteID: offer.SiteID, SurfaceID: offer.Site.ID, Cell: cell, AreaM2: offer.Site.AreaM2, Due: cloudlanding.Phases{LiquidKg: offer.ScheduledLiquidKg, IceKg: offer.ScheduledIceKg}, Request: cloudlanding.Phases{LiquidKg: offer.Original.RainKg, IceKg: offer.Original.SnowKg}}
			switch offer.Site.Kind {
			case "wet":
				node := offer.Site.WetNode
				if node < 0 || node >= len(cfg.WetSupports) || usedWet[node] {
					return nil, fmt.Errorf("C full fallout: missing/duplicate exact wet receiver")
				}
				usedWet[node] = true
				support := cfg.WetSupports[node]
				stock := f.trace.LocalQuote.Nodes[node]
				o.ExtraLiquid, o.ExtraIce = p.opening.Identity.WetExtraLiquid, p.opening.Identity.WetExtraIce
				o, err = materialOffer(p.opening.Identity, o, "wet")
				if err != nil {
					return nil, err
				}
				// Share only the authored pure dry-flotation bound. Importing this
				// helper does NOT select the new Simple wet scheme or movement law.
				capacity := cfg.DryCapacity
				if capacity != nil {
					if capacity(stock.Column.IceKg) != wetstep.SimpleDryCapacityKg(stock.Column.IceKg) {
						return nil, fmt.Errorf("C full fallout: cloud receiver did not bind the authored native dry-capacity law")
					}
					capacity = wetstep.SimpleDryCapacityKg
				}
				q, err := cloudlanding.QuoteWet(o, node, support, stock, capacity)
				if err != nil {
					return nil, err
				}
				posts := q.Postings()
				remaining, err := q.RemainingWarmJ()
				if err != nil {
					return nil, err
				}
				var reserved model.WideJ
				for _, post := range posts {
					if post.Kind == wetstep.OpenSnowMelt {
						reserved, err = model.AddWideJ(reserved, post.MeltHeatIntoNodeJ)
						if err != nil {
							return nil, err
						}
					}
				}
				shared := support.Class == wetstep.CertifiedOpen && stock.Column.LiquidKg > 0
				if shared {
					f.input.WetWarmCap[node] = remaining
				}
				f.wet = append(f.wet, wetReceiver{cell: cell, offer: offer, plan: q, trace: WetReceiverTrace{Offer: o, Node: node, Support: support, PostEStock: stock, Posts: slices.Clone(posts), ReservedMeltJ: reserved, RemainingWarmJ: remaining, SharedWindow: shared}})
				cloudPosts = append(cloudPosts, posts...)
			case "grounded-ice":
				if isGroundedLandingPolicy(p.opening.Identity.LandingPolicyID) {
					if err := f.prepareGrounded(cell, offer, o, bySupport); err != nil {
						return nil, err
					}
				}
			case "fixed-shelf":
				index, ok := bySupport[offer.Site.SourceID]
				if !ok {
					return nil, fmt.Errorf("C full fallout: shelf site lost exact fixed support")
				}
				support := cfg.IceSupports[index]
				prior := p.seam.Prepared.IceEvap[index].Stock
				o.ExtraLiquid, o.ExtraIce = p.opening.Identity.ShelfExtraLiquid, p.opening.Identity.ShelfExtraIce
				o, err = materialOffer(p.opening.Identity, o, "fixed-shelf")
				if err != nil {
					return nil, err
				}
				q, err := cloudlanding.QuoteShelf(o, support, prior, cfg.Terrain)
				if err != nil {
					return nil, err
				}
				app := q.Application()
				receipts := make([]cloudlanding.ShelfReceipt, len(app.Postings))
				for i, post := range app.Postings {
					receipts[i] = cloudlanding.ShelfReceipt{ShelfPosting: post, Accepted: true}
					if post.Rain.Parcel.Kg > 0 {
						f.applied.runoff = append(f.applied.runoff, post.Rain)
					}
				}
				preview, err := q.ConfirmShelf(p.seam.OpeningCut, t.Schedule.ID, app.IceWithActualSnow, receipts)
				if err != nil {
					return nil, err
				}
				f.input.FixedPrior[support.ID] = app.IceWithActualSnow
				f.shelf = append(f.shelf, shelfReceiver{cell: cell, index: index, offer: offer, plan: q, trace: ShelfReceiverTrace{Offer: o, Support: support, PostEStock: prior, Application: app, Preview: preview}})
			}
		}
	}
	f.trace.Prefix, err = uniquePosts(p.seam.Prepared.LocalPosts, cloudPosts)
	if err != nil {
		return nil, err
	}
	f.trace.PrefixPreview, err = cfg.Wet.QuoteSources(cloneWet(p.seam.Core.Wet), slices.Clone(f.trace.Prefix))
	if err != nil {
		return nil, err
	}
	if len(f.trace.PrefixPreview.Nodes) != len(p.seam.Core.Wet.Nodes) {
		return nil, fmt.Errorf("C full fallout: incomplete old-cloud receiving preview")
	}
	if err := checkExactPosts(f.trace.Prefix, f.trace.PrefixPreview.Postings); err != nil {
		return nil, err
	}
	for _, r := range f.trace.PrefixPreview.Postings[:len(p.seam.Prepared.LocalPosts)] {
		if !r.Accepted {
			return nil, fmt.Errorf("C full fallout: cloud prefix changed already-paid original E")
		}
	}
	previewRows, err := exactWetReceiptRows(len(cfg.WetSupports), f.trace.PrefixPreview.Postings)
	if err != nil {
		return nil, err
	}
	for i := range f.wet {
		r := &f.wet[i]
		preview, err := r.plan.ConfirmWet(p.seam.OpeningCut, p.traces[r.cell].Schedule.ID, previewRows[r.trace.Node])
		if err != nil {
			return nil, err
		}
		r.trace.Preview = preview
	}
	for node, stock := range f.trace.PrefixPreview.Nodes {
		f.input.WetPrior[node] = stock
	}
	if err := f.settlePreview(); err != nil {
		return nil, err
	}
	f.input.ExtraRunoff = slices.Clone(f.applied.runoff)
	for _, r := range f.applied.residual {
		f.input.Requests[r.Site.ID] = r.Vapor
	}
	return f, nil
}

func (f *FullPreflight) settlePreview() error {
	p := f.applied.plan
	f.applied.residual = nil
	endpoints := f.endpointsByCell(false)
	for cell := range f.applied.cells {
		t := &f.applied.cells[cell]
		ack := cloud.ScheduledFalloutReceiptV3{OpeningCut: p.seam.OpeningCut, ScheduleID: t.Schedule.ID, Endpoints: endpoints[cell]}
		settled, err := cloud.SettleFalloutV3(p.plans[cell], ack)
		if err != nil {
			return err
		}
		t.Receipt, t.Settled = ack, settled
		for i, payment := range settled.Sites {
			o := t.Offers[i]
			f.applied.residual = append(f.applied.residual, ResidualSite{Site: o.Site, SiteID: o.SiteID, Original: o.Original, Vapor: model.WaterV2Demand{RainKg: payment.VaporRainRemainingKg, SnowKg: payment.VaporSnowRemainingKg, DewKg: o.Original.DewKg}, RainCreditKg: payment.RainCreditKg, SnowCreditKg: payment.SnowCreditKg})
		}
	}
	return nil
}

// Stable subsequences, not a new ordering/payment rule. Confirmed and preview
// endpoints are gathered from their own traces; only per-cell settlement can
// accept them. Its original bare -> wet -> shelf -> grounded order matters.
func (f *FullPreflight) endpointsByCell(actual bool) [][]cloud.FalloutEndpointV3 {
	rows := make([][]cloud.FalloutEndpointV3, len(f.applied.cells))
	material := make(map[string]cloud.FalloutEndpointV3, len(f.materialBare))
	for i := range f.materialBare {
		b := &f.materialBare[i]
		if _, exists := material[b.site.SiteID]; exists {
			continue // the original lookup returned the first match
		}
		endpoint := b.trace.Preview.Endpoint
		if actual {
			endpoint = b.trace.Actual.Endpoint
		}
		material[b.site.SiteID] = endpoint
	}
	for cell := range f.applied.cells {
		for _, r := range f.applied.cells[cell].Landings {
			if r.AcceptedLiquidKg+r.AcceptedIceKg <= 0 {
				continue
			}
			endpoint, ok := material[r.SiteID]
			if !ok {
				endpoint = f.bareEndpoint(r, actual)
			}
			// Unlike other receivers, a paid bare row with a malformed empty
			// receipt must still reach the cell's original rejecting validator.
			rows[cell] = append(rows[cell], endpoint)
		}
	}
	for i := range f.wet {
		r := &f.wet[i]
		endpoint := r.trace.Preview.Endpoint
		if actual {
			endpoint = r.trace.Actual.Endpoint
		}
		appendReceiverEndpoint(rows, r.cell, endpoint)
	}
	for i := range f.shelf {
		r := &f.shelf[i]
		endpoint := r.trace.Preview.Endpoint
		if actual {
			endpoint = r.trace.Actual.Endpoint
		}
		appendReceiverEndpoint(rows, r.cell, endpoint)
	}
	f.appendGroundedEndpoints(rows, actual)
	return rows
}

func appendReceiverEndpoint(rows [][]cloud.FalloutEndpointV3, cell int, endpoint cloud.FalloutEndpointV3) {
	if cell >= 0 && cell < len(rows) && endpoint.ReceiptID != "" {
		rows[cell] = append(rows[cell], endpoint)
	}
}

func (f *FullPreflight) PlannerInput() v3.CloudFalloutPlanInput { return clonePlannerInput(f.input) }
func (f *FullPreflight) CloudPosts() []wetstep.Posting {
	return slices.Clone(f.trace.Prefix[len(f.applied.plan.seam.Prepared.LocalPosts):])
}

func (f *FullPreflight) checkOrdinary(posts []wetstep.Posting) error {
	byNode := make(map[int][]wetstep.Posting)
	for _, post := range posts {
		if post.Kind == wetstep.OpenSnowMelt {
			byNode[post.Node] = append(byNode[post.Node], post)
		}
	}
	for i := range f.wet {
		r := &f.wet[i]
		var cost model.WideJ
		for _, post := range byNode[r.trace.Node] {
			var err error
			cost, err = model.AddWideJ(cost, post.MeltHeatIntoNodeJ)
			if err != nil {
				return err
			}
		}
		r.trace.PlannedOrdinarySnowCostJ = cost
		// Eligible node uses one named pre-cloud window for old and vapor snow.
		// Unsupported/unknown cloud contacts do not acquire a new ordinary law.
		if r.trace.SharedWindow {
			if cost.High < 0 || cost.BigInt().Cmp(r.trace.RemainingWarmJ.BigInt()) > 0 {
				return fmt.Errorf("C full fallout: ordinary snow exceeded the single named pre-cloud heat remainder")
			}
			if err := r.plan.CheckOrdinarySnow(byNode[r.trace.Node]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *FullPreflight) confirm(o OrdinaryResult, capture v3.CloudFalloutPlanResult, wet wetstep.Result) (Applied, FullReceiverTrace, error) {
	if !reflect.DeepEqual(o.Core.Wet, wet.State) || !sameFinalWet(o.Trace.Wet, wet) {
		return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: ordinary core is not the one verified final wet state")
	}
	merged, err := MergeRunoffInputs(f.applied.CloudRunoff(), capture.OrdinaryRunoff)
	if err != nil {
		return Applied{}, FullReceiverTrace{}, err
	}
	if !slices.Equal(merged, o.Trace.Plan.TerrainInputs) {
		return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: receiver raw parcels were not actually merged into the original intake")
	}
	for _, t := range f.applied.cells {
		for _, r := range t.Landings {
			if r.Site.Kind == "bare" && capture.BareConsumed[r.Site.ID] != f.applied.core.Dry[r.Site.Cell].Water {
				return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: ordinary bare kernel did not consume actual received cloud")
			}
		}
	}
	// The final wet gate has already matched every receipt to the complete
	// submitted order. Scope lookup only now; no wrong or duplicate cross-node
	// reply can disappear merely because it is not in a receiver's subsequence.
	actualRows, err := exactWetReceiptRows(len(f.cfg.WetSupports), wet.Postings)
	if err != nil {
		return Applied{}, FullReceiverTrace{}, err
	}
	for i := range f.wet {
		r := &f.wet[i]
		receipts := actualRows[r.trace.Node]
		actual, err := r.plan.ConfirmWet(f.applied.plan.seam.OpeningCut, f.applied.cells[r.cell].Schedule.ID, receipts)
		if err != nil {
			return Applied{}, FullReceiverTrace{}, err
		}
		if actual.Endpoint != r.trace.Preview.Endpoint || actual.ForRequest != r.trace.Preview.ForRequest || actual.Extra != r.trace.Preview.Extra {
			return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: final wet acceptance changed provisional P credit; reject entire cut")
		}
		r.trace.Actual = actual
		cost, err := acceptedOrdinarySnowCost(r.trace.Node, r.trace.Posts, receipts)
		if err != nil {
			return Applied{}, FullReceiverTrace{}, err
		}
		r.trace.OrdinarySnowCostJ = cost
	}
	for i := range f.shelf {
		r := &f.shelf[i]
		consumed, ok := capture.FixedConsumed[r.trace.Support.ID]
		if !ok || len(o.Trace.Plan.IcePrior) <= r.index || o.Trace.Plan.IcePrior[r.index] != consumed {
			return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: actual ordinary fixed prior missing")
		}
		receipts := make([]cloudlanding.ShelfReceipt, len(r.trace.Application.Postings))
		for j, post := range r.trace.Application.Postings {
			receipts[j] = cloudlanding.ShelfReceipt{ShelfPosting: post, Accepted: true}
		}
		actual, err := r.plan.ConfirmShelf(f.applied.plan.seam.OpeningCut, f.applied.cells[r.cell].Schedule.ID, consumed, receipts)
		if err != nil {
			return Applied{}, FullReceiverTrace{}, err
		}
		if actual.Endpoint != r.trace.Preview.Endpoint || actual.ForRequest != r.trace.Preview.ForRequest || actual.Extra != r.trace.Preview.Extra {
			return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: actual shelf receipt changed provisional P credit")
		}
		r.trace.Actual, r.trace.Consumed, r.trace.Receipts = actual, consumed, receipts
	}
	if err := f.confirmGrounded(o, capture); err != nil {
		return Applied{}, FullReceiverTrace{}, err
	}
	if err := f.confirmMaterialBare(capture); err != nil {
		return Applied{}, FullReceiverTrace{}, err
	}
	actual := f.applied
	actual.valid = true
	// Rebuild atmospheric debit only from confirmed actual endpoints, then
	// compare its whole result to the provisional reservation used by P.
	endpoints := f.endpointsByCell(true)
	for cell := range actual.cells {
		t := &actual.cells[cell]
		ack := cloud.ScheduledFalloutReceiptV3{OpeningCut: f.applied.plan.seam.OpeningCut, ScheduleID: t.Schedule.ID, Endpoints: endpoints[cell]}
		settled, err := cloud.SettleFalloutV3(f.applied.plan.plans[cell], ack)
		if err != nil {
			return Applied{}, FullReceiverTrace{}, err
		}
		if !reflect.DeepEqual(settled, t.Settled) {
			return Applied{}, FullReceiverTrace{}, fmt.Errorf("C full fallout: final source debit differs from conditional ordinary-P reservation")
		}
		t.Receipt, t.Settled = ack, settled
	}
	trace := f.trace
	trace.FinalWet = wet
	trace.BareConsumed = capture.BareConsumed
	trace.FixedConsumed = capture.FixedConsumed
	trace.CloudRunoff = actual.CloudRunoff()
	trace.OrdinaryRunoff = slices.Clone(capture.OrdinaryRunoff)
	trace.MergedRunoff = merged
	for _, r := range f.wet {
		trace.Wet = append(trace.Wet, r.trace)
	}
	for _, r := range f.shelf {
		trace.Shelf = append(trace.Shelf, r.trace)
	}
	for _, r := range f.grounded {
		trace.Grounded = append(trace.Grounded, r.trace)
	}
	for _, r := range f.materialBare {
		trace.MaterialBare = append(trace.MaterialBare, r.trace)
	}
	return actual, trace, nil
}

func sameFinalWet(a, b wetstep.Result) bool {
	if (a.Postings == nil) != (b.Postings == nil) || !slices.Equal(a.Postings, b.Postings) {
		return false
	}
	a.Postings, b.Postings = nil, nil
	return reflect.DeepEqual(a, b)
}

func acceptedOrdinarySnowCost(node int, cloudPosts []wetstep.Posting, receipts []wetstep.PostingReceipt) (model.WideJ, error) {
	own := make(map[string]bool, len(cloudPosts))
	for _, p := range cloudPosts {
		own[p.ReceiptID] = true
	}
	var cost model.WideJ
	for _, ack := range receipts {
		if ack.Accepted && ack.Node == node && ack.Kind == wetstep.OpenSnowMelt && !own[ack.ReceiptID] {
			if ack.MeltHeatIntoNodeJ.High < 0 {
				return model.WideJ{}, fmt.Errorf("C full fallout: final ordinary snow has negative paid heat")
			}
			var err error
			cost, err = model.AddWideJ(cost, ack.MeltHeatIntoNodeJ)
			if err != nil {
				return model.WideJ{}, err
			}
		}
	}
	return cost, nil
}

func uniquePosts(first, second []wetstep.Posting) ([]wetstep.Posting, error) {
	out := append(slices.Clone(first), second...)
	seen := make(map[string]bool, len(out))
	for _, p := range out {
		if p.ReceiptID == "" || seen[p.ReceiptID] {
			return nil, fmt.Errorf("C full fallout: empty/duplicate source posting")
		}
		seen[p.ReceiptID] = true
	}
	return out, nil
}
func checkExactPosts(posts []wetstep.Posting, receipts []wetstep.PostingReceipt) error {
	if len(posts) != len(receipts) {
		return fmt.Errorf("C full fallout: incomplete actual source receipts")
	}
	seen := make(map[string]bool, len(posts))
	for i, p := range posts {
		if p.ReceiptID == "" || seen[p.ReceiptID] || p != receipts[i].Posting {
			return fmt.Errorf("C full fallout: changed/duplicate/reordered exact source receipt")
		}
		seen[p.ReceiptID] = true
	}
	return nil
}

// The complete transaction must already be checked. Each receiver's original
// subsequence is preserved in this private same-call index.
func exactWetReceiptRows(nodes int, postings []wetstep.PostingReceipt) ([][]wetstep.PostingReceipt, error) {
	rows := make([][]wetstep.PostingReceipt, nodes)
	counts := make([]int, nodes)
	for _, posting := range postings {
		if posting.Node < 0 || posting.Node >= nodes {
			return nil, fmt.Errorf("C full fallout: source receipt has no real wet owner")
		}
		counts[posting.Node]++
	}
	// Receiver rows own disjoint ranges with a capacity limited to the
	// original subsequence; keep previously empty rows nil.
	backing := make([]wetstep.PostingReceipt, len(postings))
	offset := 0
	for node, count := range counts {
		if count > 0 {
			rows[node] = backing[offset : offset : offset+count]
			offset += count
		}
	}
	for _, posting := range postings {
		rows[posting.Node] = append(rows[posting.Node], posting)
	}
	return rows, nil
}

func cloneWet(s wetstep.State) wetstep.State {
	s.Nodes = slices.Clone(s.Nodes)
	s.PressureRemainderKg = slices.Clone(s.PressureRemainderKg)
	return s
}
