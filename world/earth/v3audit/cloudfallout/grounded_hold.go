package cloudfalloutaudit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	flow "github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

func checkLocalLandingIdentity(site v3.SurfaceSite, o cloudlanding.Offer, x flow.LandingReceipt, cell int, seen map[int]bool) (string, error) {
	if site.Cell != cell || x.Site != site || x.SiteID != o.SiteID || site.ID != o.SurfaceID || o.Cell != cell || site.AreaM2 != o.AreaM2 || x.OpeningCut != o.OpeningCut || x.ScheduleID != o.ScheduleID || seen[site.ID] || (site.Kind != "bare" && site.Kind != "grounded-ice") {
		return "", fmt.Errorf("C full audit: local landing identity/kind/cut repeated or changed cell=%d site=%d kind=%q", cell, site.ID, site.Kind)
	}
	seen[site.ID] = true
	return site.Kind, nil
}

// A real grounded site is not an empty bare site. This identity implements
// no grounded cloud receiver, so even a positive finite scheduled share must
// stay cloud. This checker authorizes NO material proof or phase credit.
func checkBlockedGrounded(site v3.SurfaceSite, o cloudlanding.Offer, x flow.LandingReceipt, hasBareConsumed bool) error {
	if site.Kind != "grounded-ice" || site.SourceID < 0 || site.WetNode != -1 || site.ID != o.SurfaceID || site.Cell != o.Cell || site.AreaM2 != o.AreaM2 || x.Site != site || x.SiteID != o.SiteID || x.OpeningCut != o.OpeningCut || x.ScheduleID != o.ScheduleID || x.ReceiptID != "" || x.AcceptedLiquidKg != 0 || x.AcceptedIceKg != 0 || x.PhaseIntoReceiverJ != (model.WideJ{}) || x.Before != (water.DryStateV3{}) || x.Applied != (water.DrySettledV3{}) || x.BlockedReason == "" || hasBareConsumed {
		return fmt.Errorf("C full audit: grounded-held placeholder claimed a receiver or lost its actual source cell=%d site=%d", site.Cell, site.ID)
	}
	return nil
}

func checkGroundedCensus(sites []v3.SurfaceSite, seen map[int]bool) error {
	want := make(map[int]bool)
	for _, s := range sites {
		if s.Kind == "grounded-ice" {
			want[s.ID] = true
			if !seen[s.ID] {
				return fmt.Errorf("C full audit: grounded-held source omitted cell=%d site=%d", s.Cell, s.ID)
			}
		}
	}
	for id, hit := range seen {
		if !hit || !want[id] {
			return fmt.Errorf("C full audit: extra grounded-held source site=%d", id)
		}
	}
	return nil
}
