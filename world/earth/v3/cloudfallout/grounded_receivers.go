package cloudfallout

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

// Opt-in only. The previous full/v2 policy continues to retain grounded
// old clouds, so loading a new receiver cannot change an old world's law.
const GroundedLandingPolicy = "bare-grounded-wet-shelf-same-phase-d4-no-grounded-extra/v1"

// GroundedReceiverCodeSHA256 is filled from the frozen water-author bytes.
const GroundedReceiverCodeSHA256 = "ebe4e83ea5b8d67b848249c0a9443d1f12f54ce19ee3855a5ad2effcfefc3476"

func isFullLandingPolicy(policy string) bool {
	return policy == FullLandingPolicy || policy == GroundedLandingPolicy || policy == MaterialLandingPolicy
}

type GroundedReceiverTrace struct {
	Offer           cloudlanding.Offer
	Support         water.IceSupport
	PostEStock      water.IceSupportStockV3
	Application     cloudlanding.GroundedApplication
	Preview, Actual cloudlanding.GroundedResult
	Consumed        water.IceSupportStockV3
	Receipts        []cloudlanding.GroundedReceipt
}
type groundedReceiver struct {
	cell, index int
	plan        cloudlanding.GroundedPlan
	trace       GroundedReceiverTrace
}

func (f *FullPreflight) prepareGrounded(cell int, offer SiteOffer, o cloudlanding.Offer, bySupport map[int]int) error {
	index, ok := bySupport[offer.Site.SourceID]
	if !ok {
		return fmt.Errorf("C grounded: source site lost its real fixed support")
	}
	support := f.cfg.IceSupports[index]
	if support.Kind != water.GroundedIceSupport {
		return fmt.Errorf("C grounded: static grounded site belongs to a different physical support kind")
	}
	prior := f.applied.plan.seam.Prepared.IceEvap[index].Stock
	// Only the same original Rain/Snow request can be credited in this first
	// grounded identity. No owner authorization for grounded extras is implied.
	o.ExtraLiquid, o.ExtraIce = false, false
	var err error
	o, err = materialOffer(f.applied.plan.opening.Identity, o, "grounded-ice")
	if err != nil {
		return err
	}
	q, err := cloudlanding.QuoteGrounded(o, support, prior, f.cfg.Terrain)
	if err != nil {
		return err
	}
	app := q.Application()
	receipts := make([]cloudlanding.GroundedReceipt, len(app.Postings))
	for i, post := range app.Postings {
		receipts[i] = cloudlanding.GroundedReceipt{ShelfPosting: post, Accepted: true}
		if post.Rain.Parcel.Kg > 0 {
			f.applied.runoff = append(f.applied.runoff, post.Rain)
		}
	}
	preview, err := q.ConfirmGrounded(o.OpeningCut, o.ScheduleID, app.IceWithActualSnow, receipts)
	if err != nil {
		return err
	}
	f.input.FixedPrior[support.ID] = app.IceWithActualSnow
	f.grounded = append(f.grounded, groundedReceiver{cell: cell, index: index, plan: q, trace: GroundedReceiverTrace{Offer: o, Support: support, PostEStock: prior, Application: app, Preview: preview}})
	return nil
}

func (f *FullPreflight) appendGroundedEndpoints(rows [][]cloud.FalloutEndpointV3, actual bool) {
	for i := range f.grounded {
		r := &f.grounded[i]
		endpoint := r.trace.Preview.Endpoint
		if actual {
			endpoint = r.trace.Actual.Endpoint
		}
		appendReceiverEndpoint(rows, r.cell, endpoint)
	}
}

func (f *FullPreflight) confirmGrounded(o OrdinaryResult, capture v3.CloudFalloutPlanResult) error {
	for i := range f.grounded {
		r := &f.grounded[i]
		consumed, ok := capture.FixedConsumed[r.trace.Support.ID]
		if !ok || len(o.Trace.Plan.IcePrior) <= r.index || o.Trace.Plan.IcePrior[r.index] != consumed {
			return fmt.Errorf("C grounded: actual ordinary support did not consume its staged same-cut prior")
		}
		receipts := make([]cloudlanding.GroundedReceipt, len(r.trace.Application.Postings))
		// The enclosing confirm already matched ONE merged cloud+ordinary
		// RawOrigin parcel set to the real original TerrainIntake. Its later
		// D4 outlet rejection holds liquid there; it does not undo receiving.
		for j, post := range r.trace.Application.Postings {
			receipts[j] = cloudlanding.GroundedReceipt{ShelfPosting: post, Accepted: true}
		}
		actual, err := r.plan.ConfirmGrounded(f.applied.plan.seam.OpeningCut, f.applied.cells[r.cell].Schedule.ID, consumed, receipts)
		if err != nil {
			return err
		}
		if actual.Endpoint != r.trace.Preview.Endpoint || actual.ForRequest != r.trace.Preview.ForRequest || (actual.Extra != r.trace.Preview.Extra || (f.applied.plan.opening.Identity.LandingPolicyID != MaterialLandingPolicy && actual.Extra != (cloudlanding.Phases{}))) {
			return fmt.Errorf("C grounded: final same-source/phase receiving differs from the conditional remaining-P plan")
		}
		r.trace.Actual, r.trace.Consumed, r.trace.Receipts = actual, consumed, receipts
	}
	return nil
}

func cloneGroundedTrace(t GroundedReceiverTrace) GroundedReceiverTrace {
	t.Support = cloneMaterialSupport(t.Support)
	t.Application.Postings = slices.Clone(t.Application.Postings)
	t.Preview = cloneShelfLanding(t.Preview)
	t.Actual = cloneShelfLanding(t.Actual)
	t.Receipts = slices.Clone(t.Receipts)
	return t
}

func isGroundedLandingPolicy(policy string) bool {
	return policy == GroundedLandingPolicy || policy == MaterialLandingPolicy
}
