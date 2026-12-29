// Package cloudfalloutaudit checks actual old-cloud receiver receipts. These
// atoms do not issue a native ACK or replace the enclosing raw-source audit.
package cloudfalloutaudit

import (
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

const lf = int64(334_000)

func num(x int64) *big.Int { return big.NewInt(x) }
func sum(xs ...*big.Int) *big.Int {
	r := new(big.Int)
	for _, x := range xs {
		r.Add(r, x)
	}
	return r
}
func product(a, b int64) *big.Int       { return new(big.Int).Mul(num(a), num(b)) }
func difference(a, b *big.Int) *big.Int { return new(big.Int).Sub(a, b) }
func words(w model.WideJ) *big.Int {
	return auditwhole.Decode(w)
}
func encode(x *big.Int) (model.WideJ, error) {
	return auditwhole.Encode(x)
}
func exact(e model.Energy, area int64) (*big.Int, error) {
	return auditwhole.Energy(e, area)
}
func equal(name string, a, b *big.Int) error {
	if a.Cmp(b) != 0 {
		return fmt.Errorf("C fallout audit %s: got %s want %s", name, a, b)
	}
	return nil
}
func nonnegative(p cloudlanding.Phases) bool { return p.LiquidKg >= 0 && p.IceKg >= 0 }
func addKg(dst *int64, x int64) error {
	if x < 0 || *dst < 0 || x > math.MaxInt64-*dst {
		return fmt.Errorf("C fallout audit: negative or overflowing phase aggregate")
	}
	*dst += x
	return nil
}

// MaterialProof can be produced only after a receiver checker inspected its
// actual typed inventory/receipts. A plan, preview or public Accepted boolean
// cannot directly mint a proof for source settlement.
type MaterialProof struct {
	valid                                      bool
	offer                                      cloudlanding.Offer
	paid                                       cloudlanding.Phases
	endpoint                                   cloud.FalloutEndpointV3
	actualIDs                                  []string
	wetNode                                    int
	wetReservedJ, wetRemainingJ, ordinarySnowJ model.WideJ
}

func (p MaterialProof) Endpoint() cloud.FalloutEndpointV3 {
	if !p.valid {
		return cloud.FalloutEndpointV3{}
	}
	return p.endpoint
}
func checkOffer(o cloudlanding.Offer) error {
	if o.OpeningCut == "" || o.ScheduleID == "" || o.SiteID != "Bsite/"+strconv.Itoa(o.SurfaceID) || o.SurfaceID < 0 || o.Cell < 0 || o.AreaM2 <= 0 || !nonnegative(o.Due) || !nonnegative(o.Request) {
		return fmt.Errorf("C fallout audit: missing immutable same-cut/site/phase offer")
	}
	return nil
}
func landingID(o cloudlanding.Offer) string {
	return fmt.Sprintf("cloud-landing/%s/%s/%d", o.OpeningCut, o.ScheduleID, o.SurfaceID)
}
func material(o cloudlanding.Offer, paid cloudlanding.Phases, primary, extraLiquid, extraIce string, actual []string) (MaterialProof, error) {
	if err := checkOffer(o); err != nil {
		return MaterialProof{}, err
	}
	if !nonnegative(paid) || paid.LiquidKg > o.Due.LiquidKg || paid.IceKg > o.Due.IceKg || (!o.ExtraLiquid && paid.LiquidKg > o.Request.LiquidKg) || (!o.ExtraIce && paid.IceKg > o.Request.IceKg) {
		return MaterialProof{}, fmt.Errorf("C fallout audit: receiver paid beyond same-phase old-cloud authorization")
	}
	if (paid.LiquidKg > 0 || paid.IceKg > 0) && (primary == "" || len(actual) == 0) {
		return MaterialProof{}, fmt.Errorf("C fallout audit: positive landing lacks actual receiver proof")
	}
	if paid.LiquidKg > o.Request.LiquidKg && extraLiquid == "" || paid.IceKg > o.Request.IceKg && extraIce == "" {
		return MaterialProof{}, fmt.Errorf("C fallout audit: surplus lacks distinct actual phase group")
	}
	e := cloud.FalloutEndpointV3{SiteID: o.SiteID, LiquidKg: paid.LiquidKg, IceKg: paid.IceKg}
	if paid != (cloudlanding.Phases{}) {
		e.ReceiptID = primary
	}
	if paid.LiquidKg > o.Request.LiquidKg {
		e.ExtraLiquidReceiptID = extraLiquid
	}
	if paid.IceKg > o.Request.IceKg {
		e.ExtraIceReceiptID = extraIce
	}
	return MaterialProof{valid: true, offer: o, paid: paid, endpoint: e, actualIDs: append([]string(nil), actual...), wetNode: -1}, nil
}
