package cloudlanding

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type GroundedPlan struct{ fixed ShelfPlan }

type GroundedApplication = ShelfApplication
type GroundedPosting = ShelfPosting
type GroundedReceipt = ShelfReceipt
type GroundedResult = ShelfResult

// QuoteGrounded receives already-condensed old cloud onto an actual grounded
// ice support. The opening stock is post-E; this seam neither pays evaporation
// again nor advances ice time. Liquid at the 0 °C reference can enter only
// the real, same-area grounded terrain intake. The intake need not reach sea:
// a later failed outlet leaves already received rain on its land route.
func QuoteGrounded(o Offer, support water.IceSupport, opening water.IceSupportStockV3, terrain ShelfTerrain) (GroundedPlan, error) {
	p, err := quoteFixedIce(o, support, opening, terrain, fixedIceReceiver{
		kind: water.GroundedIceSupport, surface: runoff.GroundedIceSurface, name: "grounded", stage: stageGroundedCloudSnow,
	})
	if err != nil {
		return GroundedPlan{}, err
	}
	return GroundedPlan{fixed: p}, nil
}

func (p GroundedPlan) Application() GroundedApplication { return p.fixed.Application() }

// ConfirmGrounded requires exact same-cut material receipts and the staged
// grounded snow the sole ordinary ice step consumed, before melt/conduction.
// Rejected amounts still belong to the original cloud. Actual acceptance is
// eligible to pay the same site's original same-phase weather request once.
func (p GroundedPlan) ConfirmGrounded(cut, schedule string, consumed water.IceSupportStockV3, receipts []GroundedReceipt) (GroundedResult, error) {
	return p.fixed.confirmFixedIce(water.GroundedIceSupport, cut, schedule, consumed, receipts)
}

func stageGroundedCloudSnow(support water.IceSupport, opening water.IceSupportStockV3, kg int64) (water.IceSupportStockV3, error) {
	if support.Kind != water.GroundedIceSupport || kg < 0 {
		return water.IceSupportStockV3{}, fmt.Errorf("cloud landing: snow lacks its actual grounded support")
	}
	checked, err := water.PrepareIceSupportV3(support, opening, 0, model.WideJ{})
	if err != nil {
		return water.IceSupportStockV3{}, err
	}
	result := checked.Stock
	if kg > math.MaxInt64-result.Snow.Kg {
		return water.IceSupportStockV3{}, fmt.Errorf("cloud landing: grounded snow inventory overflow")
	}
	// Incoming solid has zero additional sensible cold. Only mass changes;
	// the recipient's phase enthalpy is carried separately as −Lf per kg.
	result.Snow.Kg += kg
	return result, nil
}
