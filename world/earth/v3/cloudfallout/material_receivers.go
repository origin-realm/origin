package cloudfallout

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

const MaterialLandingPolicy = "finite-old-cloud-bare-grounded-wet-shelf-real-extra-per-phase/v1"
const MaterialReceiverCodeSHA256 = "2e630aa9c036222f4943262c861fe2c1cbc72c79ac46928378e858b61263783d"

type MaterialBareTrace struct {
	Offer           cloudlanding.Offer
	Application     cloudlanding.BareApplication
	Preview, Actual cloudlanding.BareResult
	Consumed        water.DryStateV3
	Receipts        []cloudlanding.BareReceipt
}
type materialBareReceiver struct {
	cell  int
	site  SiteOffer
	plan  cloudlanding.BarePlan
	trace MaterialBareTrace
}

// The policy is authority to QUOTE a real receiver, not a material receipt.
// Each actual source/phase capability is checked by the original water API.
func materialOffer(id Identity, o cloudlanding.Offer, kind string) (cloudlanding.Offer, error) {
	if id.LandingPolicyID != MaterialLandingPolicy {
		return o, nil
	}
	enabled, err := cloudlanding.EnableStableExtra(id.ExtraPolicyID, o)
	if err != nil {
		return cloudlanding.Offer{}, err
	}
	var liquid, ice bool
	switch kind {
	case "bare":
		liquid, ice = id.BareExtraLiquid, id.BareExtraIce
	case "grounded-ice":
		liquid, ice = id.GroundedExtraLiquid, id.GroundedExtraIce
	case "wet":
		liquid, ice = id.WetExtraLiquid, id.WetExtraIce
	case "fixed-shelf":
		liquid, ice = id.ShelfExtraLiquid, id.ShelfExtraIce
	default:
		return cloudlanding.Offer{}, fmt.Errorf("C material receiving: unknown original source kind")
	}
	enabled.ExtraLiquid = enabled.ExtraLiquid && liquid
	enabled.ExtraIce = enabled.ExtraIce && ice
	return enabled, nil
}

func seedForFull(p Plan, cfg FullBinding) (Applied, []materialBareReceiver, error) {
	if p.opening.Identity.LandingPolicyID != MaterialLandingPolicy {
		a, err := applyBareSeed(p)
		return a, nil, err
	}
	a := Applied{plan: p, core: cloneCore(p.seam.Core), cells: make([]CellFallTrace, len(p.traces))}
	var receivers []materialBareReceiver
	for cell, source := range p.traces {
		t := cloneCellFall(source)
		t.Landings = nil
		ack := cloud.ScheduledFalloutReceiptV3{OpeningCut: p.seam.OpeningCut, ScheduleID: t.Schedule.ID}
		for _, offer := range t.Offers {
			r := LandingReceipt{OpeningCut: p.seam.OpeningCut, ScheduleID: t.Schedule.ID, SiteID: offer.SiteID, Site: offer.Site}
			if offer.Site.Kind != "bare" {
				r.BlockedReason = "receiver is handled by its separate true fixed/wet slot"
				t.Landings = append(t.Landings, r)
				continue
			}
			o := cloudlanding.Offer{OpeningCut: p.seam.OpeningCut, ScheduleID: t.Schedule.ID, SiteID: offer.SiteID, SurfaceID: offer.Site.ID, Cell: cell, AreaM2: offer.Site.AreaM2,
				Due: cloudlanding.Phases{LiquidKg: offer.ScheduledLiquidKg, IceKg: offer.ScheduledIceKg}, Request: cloudlanding.Phases{LiquidKg: offer.Original.RainKg, IceKg: offer.Original.SnowKg}}
			o, err := materialOffer(p.opening.Identity, o, "bare")
			if err != nil {
				return Applied{}, nil, err
			}
			q, err := cloudlanding.QuoteBare(o, cell, p.binding.Layout.Cells[cell], a.core.Dry[cell].Water, cfg.Terrain)
			if err != nil {
				return Applied{}, nil, err
			}
			app := q.Application()
			receipts := make([]cloudlanding.BareReceipt, len(app.Postings))
			for i, post := range app.Postings {
				receipts[i] = cloudlanding.BareReceipt{BarePosting: post, Accepted: true}
			}
			preview, err := q.ConfirmBare(o.OpeningCut, o.ScheduleID, app.Applied, app.Runoff, receipts)
			if err != nil {
				return Applied{}, nil, err
			}
			r.Before, r.Applied = app.Before, app.Applied
			r.AcceptedLiquidKg, r.AcceptedIceKg = preview.Endpoint.LiquidKg, preview.Endpoint.IceKg
			r.ReceiptID = preview.Endpoint.ReceiptID
			r.PhaseIntoReceiverJ = preview.PhaseIntoReceiverJ
			if r.AcceptedLiquidKg+r.AcceptedIceKg == 0 {
				r.BlockedReason = "no finite old material or no permitted real bare receiving capacity"
			} else {
				if err := verifyLanding(r); err != nil {
					return Applied{}, nil, err
				}
				ack.Endpoints = append(ack.Endpoints, preview.Endpoint)
			}
			a.core.Dry[cell].Water = app.Applied.Stock
			if app.Runoff.Parcel.Kg > 0 {
				a.runoff = append(a.runoff, app.Runoff)
			}
			receivers = append(receivers, materialBareReceiver{cell: cell, site: offer, plan: q, trace: MaterialBareTrace{Offer: o, Application: app, Preview: preview}})
			t.Landings = append(t.Landings, r)
		}
		settled, err := cloud.SettleFalloutV3(p.plans[cell], ack)
		if err != nil {
			return Applied{}, nil, err
		}
		t.Receipt, t.Settled = ack, settled
		a.cells[cell] = t
	}
	return a, receivers, nil
}

func (f *FullPreflight) bareEndpoint(r LandingReceipt, actual bool) cloud.FalloutEndpointV3 {
	for _, b := range f.materialBare {
		if b.site.SiteID == r.SiteID {
			if actual {
				return b.trace.Actual.Endpoint
			}
			return b.trace.Preview.Endpoint
		}
	}
	return cloud.FalloutEndpointV3{SiteID: r.SiteID, ReceiptID: r.ReceiptID, LiquidKg: r.AcceptedLiquidKg, IceKg: r.AcceptedIceKg}
}

func (f *FullPreflight) confirmMaterialBare(capture v3.CloudFalloutPlanResult) error {
	for i := range f.materialBare {
		b := &f.materialBare[i]
		consumed, ok := capture.BareConsumed[b.site.Site.ID]
		if !ok || consumed != b.trace.Application.Applied.Stock {
			return fmt.Errorf("C material receiving: ordinary bare path did not consume the actual same-cut old-cloud stock")
		}
		// Enclosing confirm already checked exact once-merged cloud+ordinary
		// terrain inputs. This names the real cloud overflow subparcel, not a
		// claim that its later outlet reached sea.
		receipts := make([]cloudlanding.BareReceipt, len(b.trace.Application.Postings))
		for j, post := range b.trace.Application.Postings {
			receipts[j] = cloudlanding.BareReceipt{BarePosting: post, Accepted: true}
		}
		actual, err := b.plan.ConfirmBare(b.trace.Offer.OpeningCut, b.trace.Offer.ScheduleID, b.trace.Application.Applied, b.trace.Application.Runoff, receipts)
		if err != nil {
			return err
		}
		if actual.Endpoint != b.trace.Preview.Endpoint || actual.ForRequest != b.trace.Preview.ForRequest || actual.Extra != b.trace.Preview.Extra {
			return fmt.Errorf("C material receiving: final bare receiving changed request/extra reservation")
		}
		b.trace.Actual, b.trace.Consumed, b.trace.Receipts = actual, consumed, receipts
	}
	return nil
}

func cloneMaterialBareTrace(t MaterialBareTrace) MaterialBareTrace {
	cloneApplication := func(a cloudlanding.BareApplication) cloudlanding.BareApplication {
		a.Postings = slices.Clone(a.Postings)
		a.Reasons = slices.Clone(a.Reasons)
		return a
	}
	t.Application = cloneApplication(t.Application)
	t.Preview.Application = cloneApplication(t.Preview.Application)
	t.Preview.Receipts = slices.Clone(t.Preview.Receipts)
	t.Actual.Application = cloneApplication(t.Actual.Application)
	t.Actual.Receipts = slices.Clone(t.Actual.Receipts)
	t.Receipts = slices.Clone(t.Receipts)
	return t
}

func cloneMaterialSupport(s water.IceSupport) water.IceSupport {
	if s.Calving != nil {
		coast := *s.Calving
		s.Calving = &coast
	}
	return s
}
