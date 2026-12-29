package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

type SnowConductionV3 struct {
	SnowCreditJ, SurfaceCreditJ model.WideJ
}

// QuoteSnowConductionV3 preserves the 03 two-capacity/contact law on one
// actual bare or fixed-ice support. Form the opening from paid old-stock
// sublimation and confirmed new deposition, then quote sensible exchange.
// Post the signed snow credit to the water quote and the opposing credit to
// the same active surface. Any later melt must use its residual heat window.
func QuoteSnowConductionV3(areaM2 int64, fixedIce bool, surfaceMK int32,
	afterEvaporation, incomingSnow, incomingFrost IceSupportParcel, coolingJ model.WideJ) (SnowConductionV3, error) {
	if areaM2 <= 0 || areaM2 >= maxCellAreaM2 || coolingJ.High < 0 {
		return SnowConductionV3{}, fmt.Errorf("water: V3 snow conduction lacks its area or validated heat window")
	}
	stock, err := normalizedIceParcel(afterEvaporation, areaM2)
	if err != nil {
		return SnowConductionV3{}, err
	}
	for _, arrival := range []IceSupportParcel{incomingSnow, incomingFrost} {
		deposit, err := normalizedIceParcel(arrival, areaM2)
		if err != nil {
			return SnowConductionV3{}, err
		}
		stock, err = addSupportIce(stock, deposit, areaM2)
		if err != nil {
			return SnowConductionV3{}, err
		}
	}
	budget, err := model.EnergyFromWideJ(coolingJ, areaM2)
	if err != nil {
		return SnowConductionV3{}, err
	}
	capacity := int64(soilHeatCapacityM2)
	if fixedIce {
		capacity = fixedIceHeatCapacityM2
	}
	_, surface, err := conditionSnow(stock, surfaceMK, areaM2, capacity, areaM2, budget)
	if err != nil {
		return SnowConductionV3{}, err
	}
	surfaceCredit := wholeIceEnergy(surface, areaM2)
	snowCredit, err := model.NegateWideJ(surfaceCredit)
	if err != nil {
		return SnowConductionV3{}, err
	}
	return SnowConductionV3{SnowCreditJ: snowCredit, SurfaceCreditJ: surfaceCredit}, nil
}
