// Package cloudlanding matches rate-limited old clouds to actual wet and
// fixed-shelf recipients. It creates no weather, cloud heat or second ACK.
package cloudlanding

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

type Phases struct{ LiquidKg, IceKg int64 }

// Offer is the frozen per-site share of old cloud in one atmosphere cut.
// Request is an independent climate target, not a receiving-capacity limit.
// The host must area-partition the scheduled old cloud exactly once across
// actual sites. Extra is allowed only where a real material receiver agrees.
type Offer struct {
	OpeningCut, ScheduleID, SiteID string
	SurfaceID, Cell                int
	AreaM2                         int64
	Due, Request                   Phases
	ExtraLiquid, ExtraIce          bool
}

// Confirmation is material received on this same cut. Endpoint is for
// cloud.SettleFalloutV3, never an atmospheric vapor/latent heat payment.
type Confirmation struct {
	Endpoint           cloud.FalloutEndpointV3
	ForRequest, Extra  Phases
	StillCloud         Phases
	PhaseIntoReceiverJ model.WideJ // liquid at 0 °C, solid −Lf per kg, no gas conversion
}

func (o Offer) valid() bool {
	return o.OpeningCut != "" && o.ScheduleID != "" && o.SiteID != "" && o.SurfaceID >= 0 && o.Cell >= 0 && o.AreaM2 > 0 &&
		o.Due.LiquidKg >= 0 && o.Due.IceKg >= 0 && o.Request.LiquidKg >= 0 && o.Request.IceKg >= 0
}

func (o Offer) id() string {
	return fmt.Sprintf("cloud-landing/%s/%s/%d", o.OpeningCut, o.ScheduleID, o.SurfaceID)
}

func (o Offer) allowable() Phases {
	p := o.Due
	if !o.ExtraLiquid {
		p.LiquidKg = min(p.LiquidKg, o.Request.LiquidKg)
	}
	if !o.ExtraIce {
		p.IceKg = min(p.IceKg, o.Request.IceKg)
	}
	return p
}

func (o Offer) confirmation(paid Phases) (Confirmation, error) {
	allowed := o.allowable()
	if paid.LiquidKg < 0 || paid.IceKg < 0 || paid.LiquidKg > allowed.LiquidKg || paid.IceKg > allowed.IceKg {
		return Confirmation{}, fmt.Errorf("cloud landing: paid material exceeds its same-cut authorization")
	}
	x := Confirmation{Endpoint: cloud.FalloutEndpointV3{SiteID: o.SiteID, LiquidKg: paid.LiquidKg, IceKg: paid.IceKg},
		ForRequest: Phases{min(o.Request.LiquidKg, paid.LiquidKg), min(o.Request.IceKg, paid.IceKg)},
		StillCloud: Phases{o.Due.LiquidKg - paid.LiquidKg, o.Due.IceKg - paid.IceKg}}
	if paid != (Phases{}) {
		x.Endpoint.ReceiptID = o.id() + "/material"
	}
	x.Extra = Phases{paid.LiquidKg - x.ForRequest.LiquidKg, paid.IceKg - x.ForRequest.IceKg}
	if x.Extra.LiquidKg > 0 {
		x.Endpoint.ExtraLiquidReceiptID = o.id() + "/extra-liquid"
	}
	if x.Extra.IceKg > 0 {
		x.Endpoint.ExtraIceReceiptID = o.id() + "/extra-solid"
	}
	var err error
	x.PhaseIntoReceiverJ, err = solidEnthalpy(paid.IceKg)
	return x, err
}

func solidEnthalpy(kg int64) (model.WideJ, error) {
	return model.WideJFromBig(new(big.Int).Mul(big.NewInt(kg), big.NewInt(-model.FusionJPerKg)))
}
