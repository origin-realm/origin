package cloudfalloutaudit

import (
	"fmt"
	"math"
	"strconv"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

type SiteShare struct {
	Site     v3.SurfaceSite
	Original model.WaterV2Demand
	Offer    cloudlanding.Offer
}
type ExtraPolicy struct{ Liquid, Ice bool }
type Authorization struct {
	valid    bool
	forecast Forecast
	offers   map[string]cloudlanding.Offer
	raw      map[string]model.WaterV2Demand
}
type OpeningEvidence struct {
	Cut                   string
	Geometry              cloud.ColumnGeometry
	DryMassKg             float64
	LandAreaM2            int64
	OldLiquidKg, OldIceKg int64
	Carry                 cloud.FalloutCarryV3
	SeamAir               model.Energy
	SeamVaporKg           int64
}

// Evidence must come from the true opening clouds/carry and original paid-E,
// post-air PRE-P cut. No fully settled B day or new cloud is a substitute.
func CheckSourceOpening(actual cloud.FalloutOpeningV3, e OpeningEvidence) error {
	if actual.OpeningCut != e.Cut || actual.Geometry != e.Geometry || actual.DryMassKg != e.DryMassKg || actual.LandAreaM2 != e.LandAreaM2 || actual.Carry != e.Carry || actual.Old != (cloud.ColumnState{VaporKg: e.SeamVaporKg, Sensible: e.SeamAir, LiquidCloudKg: e.OldLiquidKg, IceCloudKg: e.OldIceKg}) {
		return fmt.Errorf("C fallout audit: finite source did not use actual same-cut old clouds/carry and pre-P air")
	}
	return nil
}

func rawRequests(area int64, f model.Forcing, old water.WaterV3Carry) (water.WaterV3Requests, error) {
	var q water.WaterV3Requests
	if area <= 0 || f.PR < 0 || f.PRSN < 0 || old.PrecipRem < 0 || old.PrecipRem >= 1e9 || old.SnowfallRem < 0 || old.SnowfallRem >= 1e9 || old.EvapRem <= -1e9 || old.EvapRem >= 1e9 {
		return q, fmt.Errorf("C fallout audit: wrong raw forcing/carry")
	}
	convert := func(rate int32, rem int64) (int64, int64, error) {
		value, remainder, err := auditwhole.Daily(int64(rate), area, rem)
		if err != nil || value == math.MinInt64 {
			return 0, 0, fmt.Errorf("C fallout audit: forcing request exceeds phase representation")
		}
		return value, remainder, nil
	}
	solid := min(f.PR, f.PRSN)
	rain, rr, err := convert(f.PR-solid, old.PrecipRem)
	if err != nil {
		return q, err
	}
	snow, sr, err := convert(solid, old.SnowfallRem)
	if err != nil {
		return q, err
	}
	e, er, err := convert(f.Evap, old.EvapRem)
	if err != nil {
		return q, err
	}
	q.Requested = model.WaterV2Demand{RainKg: rain, SnowKg: snow, DewKg: max(int64(0), -e), EvapKg: max(int64(0), e)}
	q.Carry = water.WaterV3Carry{PrecipRem: rr, SnowfallRem: sr, EvapRem: er}
	q.SignedEvapKg = e
	q.SnowExcessRate = max(int32(0), f.PRSN-f.PR)
	return q, nil
}

// CheckPartition receives the immutable ORIGINAL B site census (not a trace
// that may invent recipients). Integrate raw P/E once, then prefix each whole
// cell request and finite old-cloud schedule over the same exact site areas.
func CheckPartition(cellIndex int, cell model.Cell, forcing model.Forcing, prior water.WaterV3Carry, actualRequest water.WaterV3Requests, forecast Forecast, immutableSites []v3.SurfaceSite, extras map[int]ExtraPolicy, actual []SiteShare) (Authorization, error) {
	if cellIndex < 0 || !forecast.valid || cell.AreaM2 != forecast.opening.Geometry.AreaM2 || cell.LandAreaM2() != forecast.opening.LandAreaM2 || len(immutableSites) != len(actual) || len(actual) != len(forecast.opening.Requests) {
		return Authorization{}, fmt.Errorf("C fallout audit: immutable site/source scope missing")
	}
	q, err := rawRequests(cell.AreaM2, forcing, prior)
	if err != nil {
		return Authorization{}, err
	}
	if q != actualRequest {
		return Authorization{}, fmt.Errorf("C fallout audit: raw whole-cell forcing/carry advanced more/less than once")
	}
	used, last := int64(0), -1
	offers := make(map[string]cloudlanding.Offer, len(actual))
	raw := make(map[string]model.WaterV2Demand, len(actual))
	seenOwner := make(map[string]bool)
	for i, s := range immutableSites {
		if s.ID <= last || s.Cell != cellIndex || s.AreaM2 <= 0 || s.AreaM2 > cell.AreaM2-used {
			return Authorization{}, fmt.Errorf("C fallout audit: repeated or excessive true site area")
		}
		last = s.ID
		if s.Kind == "bare" && (s.AreaM2 != cell.BareLandAreaM2() || s.SourceID != -1 || s.WetNode != -1) {
			return Authorization{}, fmt.Errorf("C fallout audit: false bare area/source")
		}
		if s.Kind == "wet" && (s.SourceID != -1 || s.WetNode < 0) {
			return Authorization{}, fmt.Errorf("C fallout audit: wet site lost actual node")
		}
		if s.Kind != "bare" && s.Kind != "wet" && s.Kind != "grounded-ice" && s.Kind != "fixed-shelf" {
			return Authorization{}, fmt.Errorf("C fallout audit: unknown surface class acquired cloud credit")
		}
		if (s.Kind == "grounded-ice" || s.Kind == "fixed-shelf") && (s.SourceID < 0 || s.WetNode != -1) {
			return Authorization{}, fmt.Errorf("C fallout audit: fixed site lost original support")
		}
		owner := fmt.Sprintf("%s/%d/%d", s.Kind, s.SourceID, s.WetNode)
		if seenOwner[owner] {
			return Authorization{}, fmt.Errorf("C fallout audit: same physical source paid a second site share")
		}
		seenOwner[owner] = true
		next := used + s.AreaM2
		var shares [6]int64
		for phase, mass := range [6]int64{q.Requested.RainKg, q.Requested.SnowKg, q.Requested.DewKg, q.Requested.EvapKg, forecast.schedule.LiquidKg, forecast.schedule.IceKg} {
			shares[phase], err = auditwhole.Partition(mass, used, next, cell.AreaM2)
			if err != nil {
				return Authorization{}, err
			}
		}
		part := model.WaterV2Demand{RainKg: shares[0], SnowKg: shares[1], DewKg: shares[2], EvapKg: shares[3]}
		id := "Bsite/" + strconv.Itoa(s.ID)
		r := forecast.opening.Requests[i]
		if r != (cloud.FalloutRequestV3{SiteID: id, RainKg: part.RainKg, SnowKg: part.SnowKg}) {
			return Authorization{}, fmt.Errorf("C fallout audit: site-phase request was inferred from payment instead of original raw prefix")
		}
		x := extras[s.ID]
		offer := cloudlanding.Offer{OpeningCut: forecast.opening.OpeningCut, ScheduleID: forecast.schedule.ID, SiteID: id, SurfaceID: s.ID, Cell: s.Cell, AreaM2: s.AreaM2, Request: cloudlanding.Phases{LiquidKg: part.RainKg, IceKg: part.SnowKg}, Due: cloudlanding.Phases{LiquidKg: shares[4], IceKg: shares[5]}, ExtraLiquid: x.Liquid, ExtraIce: x.Ice}
		if actual[i] != (SiteShare{Site: s, Original: part, Offer: offer}) {
			return Authorization{}, fmt.Errorf("C fallout audit: same-cell/site/phase area-prefix or explicit extra identity differs")
		}
		offers[id] = offer
		raw[id] = part
		used = next
	}
	if used != cell.AreaM2 {
		return Authorization{}, fmt.Errorf("C fallout audit: original surfaces did not cover their parent once")
	}
	for id := range extras {
		if _, ok := offers["Bsite/"+strconv.Itoa(id)]; !ok {
			return Authorization{}, fmt.Errorf("C fallout audit: extra phase policy names a nonexistent site")
		}
	}
	return Authorization{valid: true, forecast: forecast, offers: offers, raw: raw}, nil
}
