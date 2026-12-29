package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type v3StablePhaseSummary struct {
	ScheduledKg             string `json:"scheduled_kg"`
	ExcludedBySameSitePKg   string `json:"excluded_by_same_site_phase_p_kg"`
	EligibleButUnreceivedKg string `json:"within_fallout_policy_but_unreceived_kg"`
	ActuallyReceivedKg      string `json:"actually_received_kg"`
	ExtraBeyondOriginalPKg  string `json:"extra_beyond_original_p_kg"`
}

type v3StableLandingSummary struct {
	Sites  int                  `json:"sites"`
	Liquid v3StablePhaseSummary `json:"liquid"`
	Ice    v3StablePhaseSummary `json:"ice"`
}

type v3StablePhaseTally struct {
	scheduled, excluded, unreceived, accepted, extra big.Int
}

func (t *v3StablePhaseTally) fold(scheduled, existingP, credited, extra int64, allowExtra bool) error {
	eligible := scheduled // The locked finite fall law, not prescribed P.
	if !allowExtra {
		eligible = min(existingP, scheduled)
	}
	if min(scheduled, existingP, credited, extra) < 0 || credited > min(existingP, eligible) || extra > eligible-credited ||
		credited != min(existingP, credited+extra) {
		return fmt.Errorf("site fallout exceeds its old source/policy or credits prescribed P out of order")
	}
	var kg big.Int
	t.scheduled.Add(&t.scheduled, kg.SetInt64(scheduled))
	t.excluded.Add(&t.excluded, kg.SetInt64(scheduled-eligible))
	t.unreceived.Add(&t.unreceived, kg.SetInt64(eligible-credited-extra))
	t.accepted.Add(&t.accepted, kg.SetInt64(credited+extra))
	t.extra.Add(&t.extra, kg.SetInt64(extra))
	return nil
}

func (t *v3StablePhaseTally) summary() v3StablePhaseSummary {
	return v3StablePhaseSummary{
		ScheduledKg:             t.scheduled.String(),
		ExcludedBySameSitePKg:   t.excluded.String(),
		EligibleButUnreceivedKg: t.unreceived.String(),
		ActuallyReceivedKg:      t.accepted.String(),
		ExtraBeyondOriginalPKg:  t.extra.String(),
	}
}

// Read exact candidate site/source/receipt values only after the full audit.
// The caller stages the small result and publishes it after the matching ACK.
func summarizeV3StableLanding(r cloudfallout.FullTrace, wet []wetstep.Support, extra v3StableExtraPolicy) (map[string]v3StableLandingSummary, error) {
	type group struct {
		count       int
		liquid, ice v3StablePhaseTally
	}
	tally := make(map[string]*group)
	for cell, c := range r.Cells {
		f := c.Fall
		if len(f.Offers) != len(f.Settled.Sites) {
			return nil, fmt.Errorf("V3 stable fallout report: cell %d lost actual site receipts", cell)
		}
		for i, offer := range f.Offers {
			got := f.Settled.Sites[i]
			if got.SiteID != offer.SiteID || cell != offer.Site.Cell {
				return nil, fmt.Errorf("V3 stable fallout report: site/cell identity changed")
			}
			class := offer.Site.Kind
			var allowLiquid, allowIce bool
			switch class {
			case "bare":
				allowLiquid, allowIce = extra.BareLiquid, extra.BareIce
			case "grounded-ice":
				allowLiquid, allowIce = extra.GroundedLiquid, extra.GroundedIce
			case "fixed-shelf":
				allowLiquid, allowIce = extra.ShelfLiquid, extra.ShelfIce
			case "wet":
				allowLiquid, allowIce = extra.WetLiquid, extra.WetIce
				node := offer.Site.WetNode
				if node < 0 || node >= len(wet) || wet[node].Cell != cell {
					return nil, fmt.Errorf("V3 stable fallout report: wet owner was not the original source support")
				}
				switch wet[node].Class {
				case wetstep.CertifiedOpen:
					class = "certified_open"
				case wetstep.UnknownClosed:
					class = "unknown_closed"
				case wetstep.UnderFixedShelf:
					class = "under_fixed_shelf"
				default:
					return nil, fmt.Errorf("V3 stable fallout report: unknown wet class")
				}
			default:
				return nil, fmt.Errorf("V3 stable fallout report: no source policy for %q", class)
			}
			g := tally[class]
			if g == nil {
				g = &group{}
				tally[class] = g
			}
			if err := g.liquid.fold(offer.ScheduledLiquidKg, offer.Original.RainKg, got.RainCreditKg, got.ExtraLiquidKg, allowLiquid); err != nil {
				return nil, fmt.Errorf("V3 stable fallout report: liquid at cell %d site %d: %w", cell, offer.Site.ID, err)
			}
			if err := g.ice.fold(offer.ScheduledIceKg, offer.Original.SnowKg, got.SnowCreditKg, got.ExtraIceKg, allowIce); err != nil {
				return nil, fmt.Errorf("V3 stable fallout report: ice at cell %d site %d: %w", cell, offer.Site.ID, err)
			}
			g.count++
		}
	}
	out := make(map[string]v3StableLandingSummary, len(tally))
	for name, g := range tally {
		out[name] = v3StableLandingSummary{Sites: g.count, Liquid: g.liquid.summary(), Ice: g.ice.summary()}
	}
	return out, nil
}
