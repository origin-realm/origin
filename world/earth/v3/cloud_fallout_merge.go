package v3

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// MergeCloudFalloutRunoff preserves the original per-origin routing law: separately
// prefix-rounding cloud and ordinary overflow would change which raw point
// receives a kg. There is exactly ONE parcel per origin before TerrainIntake.
func MergeCloudFalloutRunoff(cloudInput, ordinary []runoff.RunoffInput) ([]runoff.RunoffInput, error) {
	pools := make(map[runoff.RunoffOrigin]runoff.Liquid)
	for _, group := range [][]runoff.RunoffInput{cloudInput, ordinary} {
		for _, in := range group {
			if in.From.CellID < 0 || in.Parcel.Kg < 0 || in.Parcel.Kg == 0 && in.Parcel.SensibleJ != (model.WideJ{}) {
				return nil, fmt.Errorf("C fallout: invalid actual source runoff parcel")
			}
			switch in.From.Surface {
			case runoff.BareLandSurface:
				if in.From.IceSupportID != -1 {
					return nil, fmt.Errorf("C fallout: bare runoff has foreign fixed support")
				}
			case runoff.GroundedIceSurface, runoff.ShelfTopSurface:
				if in.From.IceSupportID < 0 {
					return nil, fmt.Errorf("C fallout: fixed runoff lost its true support")
				}
			default:
				return nil, fmt.Errorf("C fallout: unknown terrain origin")
			}
			if in.Parcel.Kg == 0 {
				continue
			}
			old := pools[in.From]
			if in.Parcel.Kg > math.MaxInt64-old.Kg {
				return nil, fmt.Errorf("C fallout: source runoff mass overflow")
			}
			old.Kg += in.Parcel.Kg
			var err error
			old.SensibleJ, err = model.AddWideJ(old.SensibleJ, in.Parcel.SensibleJ)
			if err != nil {
				return nil, err
			}
			pools[in.From] = old
		}
	}
	out := make([]runoff.RunoffInput, 0, len(pools))
	for origin, parcel := range pools {
		out = append(out, runoff.RunoffInput{From: origin, Parcel: parcel})
	}
	slices.SortFunc(out, func(a, b runoff.RunoffInput) int {
		if n := cmp.Compare(a.From.CellID, b.From.CellID); n != 0 {
			return n
		}
		if n := cmp.Compare(a.From.Surface, b.From.Surface); n != 0 {
			return n
		}
		return cmp.Compare(a.From.IceSupportID, b.From.IceSupportID)
	})
	return out, nil
}
