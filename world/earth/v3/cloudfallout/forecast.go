package cloudfallout

import (
	"fmt"
	"math/big"
	"slices"
	"strconv"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

// Forecast pins OLD clouds and the actual declared pre-P H/V seam. The rate
// is a ceiling, never a debit or a reduction of ordinary rain/snow requests.
func Forecast(b Binding, opening State, seam Seam) (Plan, error) {
	n := len(b.Layout.Cells)
	if n == 0 || len(opening.Core.Dry) != n || len(opening.Clouds) != n || len(opening.Carry) != n || len(b.Columns) != n || len(seam.Core.Dry) != n || len(seam.Requests) != n ||
		seam.OpeningCut == "" || seam.BeforePSHA256 == "" || opening.Core.Day < 0 || opening.Core.Day == int64(^uint64(0)>>1) || seam.Core.Day != opening.Core.Day || seam.Core.RunoffSHA256 != opening.Core.RunoffSHA256 || seam.Core.IceSupportsSHA256 != opening.Core.IceSupportsSHA256 {
		return Plan{}, fmt.Errorf("C fallout: missing same-day actual pre-P seam; no completed B rewind allowed")
	}
	if err := validateIdentity(opening.Identity, b); err != nil {
		return Plan{}, err
	}
	if len(seam.Prepared.Dry) != n || !slices.Equal(seam.Prepared.Requests, seam.Requests) || len(seam.Air.Air) != n || len(seam.Air.VaporKg) != n {
		return Plan{}, fmt.Errorf("C fallout: original E/air receipts are missing")
	}
	for i, d := range seam.Core.Dry {
		if d.Heat.Air != seam.Air.Air[i] || d.VaporKg != seam.Air.VaporKg[i] || d.Heat.Land != seam.Prepared.Dry[i].Heat.Land || d.Heat.FixedIce != seam.Prepared.Dry[i].Heat.FixedIce || d.Water != seam.Prepared.Dry[i].Water || d.Flora != seam.Prepared.Dry[i].Flora {
			return Plan{}, fmt.Errorf("C fallout: pre-P stock is not the same original paid E/air frame")
		}
	}

	byCell := make([][]v3.SurfaceSite, n)
	last := -1
	seenSource := make(map[string]bool)
	for _, s := range b.Sites {
		if s.ID <= last || s.Cell < 0 || s.Cell >= n || s.AreaM2 <= 0 {
			return Plan{}, fmt.Errorf("C fallout: changed original site order/support")
		}
		last = s.ID
		switch s.Kind {
		case "bare", "grounded-ice", "fixed-shelf", "wet":
		default:
			return Plan{}, fmt.Errorf("C fallout: unknown original B source kind")
		}
		if s.Kind == "bare" && (s.AreaM2 != b.Layout.Cells[s.Cell].BareLandAreaM2() || s.SourceID != -1 || s.WetNode != -1) {
			return Plan{}, fmt.Errorf("C fallout: false bare source")
		}
		if (s.Kind == "grounded-ice" || s.Kind == "fixed-shelf") && (s.SourceID < 0 || s.WetNode != -1) {
			return Plan{}, fmt.Errorf("C fallout: invalid true fixed receiver identity")
		}
		if s.Kind == "wet" && (s.SourceID != -1 || s.WetNode < 0) {
			return Plan{}, fmt.Errorf("C fallout: invalid true wet receiver identity")
		}
		key := fmt.Sprintf("%d/%s/%d/%d", s.Cell, s.Kind, s.SourceID, s.WetNode)
		if seenSource[key] {
			return Plan{}, fmt.Errorf("C fallout: repeated actual source support")
		}
		seenSource[key] = true
		byCell[s.Cell] = append(byCell[s.Cell], s)
	}
	p := Plan{valid: true, binding: cloneBinding(b), opening: opening, seam: seam, plans: make([]cloud.FalloutPlanV3, n), traces: make([]CellFallTrace, n)}
	p.opening.Core = cloneCore(opening.Core)
	p.opening.Clouds = slices.Clone(opening.Clouds)
	p.opening.Carry = slices.Clone(opening.Carry)
	p.seam = cloneSeam(seam)
	for cell, c := range b.Layout.Cells {
		geometry, err := cloud.V3BGeometry(c.AreaM2, b.Columns[cell].FixedPressurePa, b.Columns[cell].DryMassKg)
		if err != nil || geometry != b.Columns[cell].Geometry {
			return Plan{}, fmt.Errorf("C fallout: changed actual B column %d", cell)
		}
		areas := make([]water.WaterV3SiteArea, len(byCell[cell]))
		for i, s := range byCell[cell] {
			areas[i] = water.WaterV3SiteArea{SiteID: s.ID, AreaM2: s.AreaM2}
		}
		parts, err := water.PartitionDemandV3(seam.Requests[cell].Requested, c.AreaM2, areas)
		if err != nil {
			return Plan{}, err
		}
		requests := make([]cloud.FalloutRequestV3, len(parts))
		for i, q := range parts {
			requests[i] = cloud.FalloutRequestV3{SiteID: "Bsite/" + strconv.Itoa(q.SiteID), RainKg: q.Requested.RainKg, SnowKg: q.Requested.SnowKg}
		}
		o := cloud.FalloutOpeningV3{OpeningCut: seam.OpeningCut, Geometry: geometry, DryMassKg: b.Columns[cell].DryMassKg, LandAreaM2: c.LandAreaM2(),
			Old: cloud.ColumnState{VaporKg: seam.Core.Dry[cell].VaporKg, Sensible: seam.Core.Dry[cell].Heat.Air, LiquidCloudKg: opening.Clouds[cell].LiquidKg, IceCloudKg: opening.Clouds[cell].IceKg}, Carry: opening.Carry[cell], Requests: requests}
		p.plans[cell], err = cloud.ForecastFalloutV3(o, opening.Identity.Enabled)
		if err != nil {
			return Plan{}, err
		}
		schedule := p.plans[cell].Schedule()
		t := CellFallTrace{Opening: o, Schedule: schedule}
		cumulative := int64(0)
		for i, s := range byCell[cell] {
			next := cumulative + s.AreaM2
			l := prefix(schedule.LiquidKg, next, c.AreaM2) - prefix(schedule.LiquidKg, cumulative, c.AreaM2)
			ice := prefix(schedule.IceKg, next, c.AreaM2) - prefix(schedule.IceKg, cumulative, c.AreaM2)
			t.Offers = append(t.Offers, SiteOffer{Site: s, SiteID: requests[i].SiteID, Original: parts[i].Requested, ScheduledLiquidKg: l, ScheduledIceKg: ice, LiquidCeilingKg: min(l, parts[i].Requested.RainKg), IceCeilingKg: min(ice, parts[i].Requested.SnowKg)})
			cumulative = next
		}
		p.traces[cell] = t
	}
	return p, nil
}
func prefix(mass, area, total int64) int64 {
	return new(big.Int).Quo(new(big.Int).Mul(big.NewInt(mass), big.NewInt(area)), big.NewInt(total)).Int64()
}
