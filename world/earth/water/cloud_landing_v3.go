package water

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

// StageShelfCloudSnowV3 puts already solid 0 °C water on its real shelf top.
// It does not run another surface day, use heat, change the day's eligible
// old snow, or admit anything to SMB. The sole later IceSupportV3 settlement
// sees this opening parcel and may change phase only on its own paid window.
func StageShelfCloudSnowV3(support IceSupport, prior IceSupportStockV3, kg int64) (IceSupportStockV3, error) {
	if support.Kind != ShelfIceSupport || kg < 0 {
		return IceSupportStockV3{}, fmt.Errorf("water: old cloud snow lacks its exact shelf-top recipient")
	}
	opening, err := PrepareIceSupportV3(support, prior, 0, model.WideJ{})
	if err != nil {
		return IceSupportStockV3{}, err
	}
	prior = opening.Stock
	stock, err := normalizedIceParcel(prior.Snow, support.AreaM2)
	if err != nil {
		return IceSupportStockV3{}, err
	}
	total, err := addSupportIce(stock, IceStock{MassKg: kg}, support.AreaM2)
	if err != nil {
		return IceSupportStockV3{}, err
	}
	prior.Snow = iceSupportParcel(total, support.AreaM2)
	return prior, nil
}
