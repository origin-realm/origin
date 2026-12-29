package water

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

// WaterV3Carry holds the two independent precipitation fractions and the
// signed evaporation fraction. All have denominator 1e9; evaporation
// truncates toward zero and may retain a negative fractional kilogram.
type WaterV3Carry struct {
	PrecipRem, SnowfallRem, EvapRem int64
}

type WaterV3Requests struct {
	Requested      model.WaterV2Demand
	Carry          WaterV3Carry
	SignedEvapKg   int64
	SnowExcessRate int32
}

func DemandV3(cell model.Cell, forcing model.Forcing, prior WaterV3Carry) (WaterV3Requests, error) {
	if err := validateCell(cell); err != nil {
		return WaterV3Requests{}, err
	}
	if prior.PrecipRem < 0 || prior.PrecipRem >= fluxScale || prior.SnowfallRem < 0 || prior.SnowfallRem >= fluxScale ||
		prior.EvapRem <= -fluxScale || prior.EvapRem >= fluxScale {
		return WaterV3Requests{}, fmt.Errorf("water: noncanonical V3 forcing remainder")
	}
	carry := model.WaterState{PrecipRem: prior.PrecipRem, SnowfallRem: prior.SnowfallRem}
	rain, snow, excess, err := precipitationRequest(forcing, cell.AreaM2, &carry)
	if err != nil {
		return WaterV3Requests{}, err
	}
	e, eRem, err := rateMass(forcing.Evap, cell.AreaM2, prior.EvapRem)
	if err != nil {
		return WaterV3Requests{}, err
	}
	return WaterV3Requests{Requested: model.WaterV2Demand{RainKg: rain, SnowKg: snow, DewKg: max(0, -e), EvapKg: max(0, e)},
		Carry:        WaterV3Carry{PrecipRem: carry.PrecipRem, SnowfallRem: carry.SnowfallRem, EvapRem: eRem},
		SignedEvapKg: e, SnowExcessRate: excess}, nil
}

type WaterV3SiteArea struct {
	SiteID int
	AreaM2 int64
}

type WaterV3SiteDemand struct {
	SiteID    int
	Requested model.WaterV2Demand
}

// PartitionDemandV3 gives each mutually exclusive surface support its exact
// integer areal share of the same climate demand. This is a declared uniform
// subgrid forcing assumption, not an observed rain or snow map. All areas
// must be represented, including any site that cannot realize its request.
func PartitionDemandV3(request model.WaterV2Demand, cellArea int64, sites []WaterV3SiteArea) ([]WaterV3SiteDemand, error) {
	if cellArea <= 0 || !validV3Demand(request) || request.EvapKg > 0 && request.DewKg > 0 {
		return nil, fmt.Errorf("water: invalid V3 climate demand or cell area")
	}
	var covered int64
	var previous model.WaterV2Demand
	seen := make(map[int]bool, len(sites))
	out := make([]WaterV3SiteDemand, len(sites))
	for i, site := range sites {
		if site.SiteID < 0 || seen[site.SiteID] || site.AreaM2 <= 0 || site.AreaM2 > cellArea-covered {
			return nil, fmt.Errorf("water: V3 site supports overlap or have no area")
		}
		seen[site.SiteID], covered = true, covered+site.AreaM2
		prefix := model.WaterV2Demand{RainKg: areaShare(request.RainKg, covered, cellArea),
			SnowKg: areaShare(request.SnowKg, covered, cellArea), DewKg: areaShare(request.DewKg, covered, cellArea),
			EvapKg: areaShare(request.EvapKg, covered, cellArea)}
		out[i] = WaterV3SiteDemand{SiteID: site.SiteID, Requested: subtractV3Demand(prefix, previous)}
		previous = prefix
	}
	if covered != cellArea {
		return nil, fmt.Errorf("water: V3 sites do not cover the whole cell")
	}
	return out, nil
}

// QuoteCondensationV3 allocates only vapor present after transport, then
// partitions each funded phase among the originally requested sites. The
// output is an offer: rejection leaves the unmet mass as vapor, not a new
// forcing source or a forced transfer onto a different support.
func QuoteCondensationV3(vaporKg int64, requests []WaterV3SiteDemand) ([]WaterV3SiteDemand, error) {
	total, err := totalV3Condensation(requests)
	if err != nil {
		return nil, err
	}
	paid, err := fundCondensation(total, 0, vaporKg)
	if err != nil {
		return nil, err
	}
	var covered, previous model.WaterV2Demand
	offers := make([]WaterV3SiteDemand, len(requests))
	for i, site := range requests {
		covered.RainKg += site.Requested.RainKg
		covered.SnowKg += site.Requested.SnowKg
		covered.DewKg += site.Requested.DewKg
		prefix := model.WaterV2Demand{RainKg: areaShare(paid.RainKg, covered.RainKg, total.RainKg),
			SnowKg: areaShare(paid.SnowKg, covered.SnowKg, total.SnowKg), DewKg: areaShare(paid.DewKg, covered.DewKg, total.DewKg)}
		offers[i] = WaterV3SiteDemand{SiteID: site.SiteID, Requested: subtractV3Demand(prefix, previous)}
		previous = prefix
	}
	return offers, nil
}

// ResolveCondensationV3 computes actual vapor withdrawal exclusively from
// confirmed local operations and wetstep ACKs. The caller is responsible for
// matching wet posting IDs before supplying site confirmations here. Omitted
// confirmations represent fully rejected offers, never paid water.
func ResolveCondensationV3(vaporKg int64, offers, confirmed []WaterV3SiteDemand) (int64, model.WaterV2Demand, error) {
	if _, err := totalV3Condensation(offers); err != nil {
		return 0, model.WaterV2Demand{}, err
	}
	paid, err := totalV3Condensation(confirmed)
	if err != nil {
		return 0, model.WaterV2Demand{}, err
	}
	index := make(map[int]model.WaterV2Demand, len(offers))
	for _, offer := range offers {
		if offer.Requested.EvapKg != 0 {
			return 0, model.WaterV2Demand{}, fmt.Errorf("water: raw evaporation request supplied as a V3 condensation offer")
		}
		index[offer.SiteID] = offer.Requested
	}
	for _, accepted := range confirmed {
		offer, exists := index[accepted.SiteID]
		if !exists || !validV3Demand(subtractV3Demand(offer, accepted.Requested)) || accepted.Requested.EvapKg != 0 {
			return 0, model.WaterV2Demand{}, fmt.Errorf("water: V3 deposition exceeded or did not match its offered site")
		}
	}
	withdrawal := paid.RainKg
	if err := addMass(&withdrawal, paid.SnowKg); err != nil {
		return 0, model.WaterV2Demand{}, err
	}
	if err := addMass(&withdrawal, paid.DewKg); err != nil {
		return 0, model.WaterV2Demand{}, err
	}
	if vaporKg < withdrawal {
		return 0, model.WaterV2Demand{}, fmt.Errorf("water: V3 deposition withdraws absent vapor")
	}
	return vaporKg - withdrawal, paid, nil
}

func totalV3Condensation(requests []WaterV3SiteDemand) (model.WaterV2Demand, error) {
	seen := make(map[int]bool, len(requests))
	var total model.WaterV2Demand
	for _, site := range requests {
		q := site.Requested
		if site.SiteID < 0 || seen[site.SiteID] || !validV3Demand(q) {
			return model.WaterV2Demand{}, fmt.Errorf("water: invalid or repeated V3 condensation destination")
		}
		seen[site.SiteID] = true
		if err := addMass(&total.RainKg, q.RainKg); err != nil {
			return model.WaterV2Demand{}, err
		}
		if err := addMass(&total.SnowKg, q.SnowKg); err != nil {
			return model.WaterV2Demand{}, err
		}
		if err := addMass(&total.DewKg, q.DewKg); err != nil {
			return model.WaterV2Demand{}, err
		}
	}
	return total, nil
}

func validV3Demand(q model.WaterV2Demand) bool {
	return q.RainKg >= 0 && q.SnowKg >= 0 && q.DewKg >= 0 && q.EvapKg >= 0
}

func subtractV3Demand(maximum, part model.WaterV2Demand) model.WaterV2Demand {
	return model.WaterV2Demand{RainKg: maximum.RainKg - part.RainKg, SnowKg: maximum.SnowKg - part.SnowKg,
		DewKg: maximum.DewKg - part.DewKg, EvapKg: maximum.EvapKg - part.EvapKg}
}

// DryStateV3 owns only bare soil and bare snow; fixed ice and terrain
// detention have their own support-indexed states. Soil water is at the
// reference liquid enthalpy; the active ground heat bank stays separate.
type DryStateV3 struct {
	SoilLiquidKg int64
	Snow         IceSupportParcel
	Carry        WaterV3Carry
}

type DryPreparedV3 struct {
	Stock                          DryStateV3
	SnowSublimated                 IceSupportParcel
	LiquidEvaporatedKg             int64
	SnowEvapHeatJ, LiquidEvapHeatJ model.WideJ
}

type DrySettledV3 struct {
	Stock                  DryStateV3
	Melted                 IceSupportParcel
	MeltHeatJ, ConductionJ model.WideJ
	RunoffKg               int64 // delivered to terrain storage, not to an assumed receiving sea
}

func InitializeDryV3(bareAreaM2 int64) (DryStateV3, error) {
	capacity, err := DrySoilCapacityV3(bareAreaM2)
	return DryStateV3{SoilLiquidKg: capacity / 2}, err
}

// DrySoilCapacityV3 is the existing V3 bare soil bucket limit in kilograms.
func DrySoilCapacityV3(bareAreaM2 int64) (int64, error) {
	return checkDryV3(bareAreaM2, DryStateV3{})
}

// PrepareDryV3 pays only from opening bare snow followed by opening soil
// liquid (the preserved 03 bare-surface priority). The liquid heat window
// is the opening shared ground allowance before the snow debit.
func PrepareDryV3(bareAreaM2 int64, prior DryStateV3, requestedKg int64,
	snowHeatJ, liquidHeatJ model.WideJ) (DryPreparedV3, error) {
	if _, err := checkDryV3(bareAreaM2, prior); err != nil {
		return DryPreparedV3{}, err
	}
	if requestedKg < 0 || snowHeatJ.High < 0 || liquidHeatJ.High < 0 || (bareAreaM2 == 0 && requestedKg != 0) {
		return DryPreparedV3{}, fmt.Errorf("water: invalid V3 bare evaporation request or heat window")
	}
	if bareAreaM2 == 0 {
		return DryPreparedV3{Stock: prior}, nil
	}
	snow, err := normalizedIceParcel(prior.Snow, bareAreaM2)
	if err != nil {
		return DryPreparedV3{}, err
	}
	snow, sublime, usedSnowHeat, err := payIceSupportPhase(snow, requestedKg, snowHeatJ,
		model.VaporizationJPerKg+model.FusionJPerKg, bareAreaM2)
	if err != nil {
		return DryPreparedV3{}, err
	}
	// The same active ground may also expose liquid. Never let the liquid
	// quota spend heat already paid by the same source's snow sublimation.
	liquidHeat := new(big.Int).Sub(liquidHeatJ.BigInt(), usedSnowHeat.BigInt())
	liquidHeat.Quo(liquidHeat, big.NewInt(model.VaporizationJPerKg))
	availableLiquid := min(requestedKg-sublime.Kg, prior.SoilLiquidKg)
	if liquidHeat.Sign() <= 0 {
		availableLiquid = 0
	} else if liquidHeat.IsInt64() {
		availableLiquid = min(availableLiquid, liquidHeat.Int64())
	}
	spentLiquid := new(big.Int).Mul(big.NewInt(availableLiquid), big.NewInt(model.VaporizationJPerKg))
	spent, err := model.WideJFromBig(spentLiquid)
	if err != nil {
		return DryPreparedV3{}, err
	}
	prior.Snow = iceSupportParcel(snow, bareAreaM2)
	prior.SoilLiquidKg -= availableLiquid
	return DryPreparedV3{Stock: prior, SnowSublimated: sublime, LiquidEvaporatedKg: availableLiquid,
		SnowEvapHeatJ: usedSnowHeat, LiquidEvapHeatJ: spent}, nil
}

func SettleDryV3(bareAreaM2 int64, prior DryStateV3, rainKg, dewLiquidKg int64, snowfall, frost IceSupportParcel,
	meltRequestKg int64, meltHeatJ, conductionJ model.WideJ) (DrySettledV3, error) {
	capacity, err := checkDryV3(bareAreaM2, prior)
	if err != nil || rainKg < 0 || dewLiquidKg < 0 || meltRequestKg < 0 {
		return DrySettledV3{}, fmt.Errorf("water: invalid bare deposition or opening storage")
	}
	if bareAreaM2 == 0 {
		if rainKg != 0 || dewLiquidKg != 0 || snowfall != (IceSupportParcel{}) || frost != (IceSupportParcel{}) ||
			meltRequestKg != 0 || meltHeatJ != (model.WideJ{}) || conductionJ != (model.WideJ{}) {
			return DrySettledV3{}, fmt.Errorf("water: deposition or heat bookkeeping occupies absent bare land")
		}
		return DrySettledV3{Stock: prior}, nil
	}
	snow, err := normalizedIceParcel(prior.Snow, bareAreaM2)
	if err != nil {
		return DrySettledV3{}, err
	}
	for _, p := range []IceSupportParcel{snowfall, frost} {
		addition, err := normalizedIceParcel(p, bareAreaM2)
		if err != nil {
			return DrySettledV3{}, err
		}
		snow, err = addSupportIce(snow, addition, bareAreaM2)
		if err != nil {
			return DrySettledV3{}, err
		}
	}
	cold, err := model.AddWideJ(wholeIceEnergy(snow.Sensible, bareAreaM2), conductionJ)
	if err != nil {
		return DrySettledV3{}, err
	}
	snow, err = normalizedIceParcel(IceSupportParcel{Kg: snow.MassKg, ColdJ: cold}, bareAreaM2)
	if err != nil {
		return DrySettledV3{}, err
	}
	snow, melted, spent, err := payIceSupportPhase(snow, meltRequestKg, meltHeatJ, model.FusionJPerKg, bareAreaM2)
	if err != nil {
		return DrySettledV3{}, err
	}
	prior.Snow = iceSupportParcel(snow, bareAreaM2)
	for _, liquid := range []int64{rainKg, dewLiquidKg, melted.Kg} {
		if err := addMass(&prior.SoilLiquidKg, liquid); err != nil {
			return DrySettledV3{}, err
		}
	}
	runoff := max(0, prior.SoilLiquidKg-capacity)
	prior.SoilLiquidKg -= runoff
	return DrySettledV3{Stock: prior, Melted: melted, MeltHeatJ: spent, ConductionJ: conductionJ, RunoffKg: runoff}, nil
}

func checkDryV3(area int64, stock DryStateV3) (int64, error) {
	if area < 0 || area >= maxCellAreaM2 || stock.SoilLiquidKg < 0 || (area == 0 && stock.Snow != (IceSupportParcel{})) {
		return 0, fmt.Errorf("water: invalid V3 bare soil or snow support")
	}
	capacity, err := massAtDepth(area, soilCapacityKgM2)
	if err != nil || stock.SoilLiquidKg > capacity {
		return 0, fmt.Errorf("water: invalid opening V3 soil capacity")
	}
	return capacity, nil
}
