package cloudfalloutaudit

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// CheckBare inspects the actual pre-ordinary SettleDry result. Cloud liquid
// is 0-C liquid and cloud ice remains fresh snow, with no new air latent heat.
// This first bare contract has no independently authorized extra-only slot.
func CheckBare(o cloudlanding.Offer, before water.DryStateV3, applied water.DrySettledV3, endpoint cloud.FalloutEndpointV3, phaseIntoJ model.WideJ) (MaterialProof, error) {
	if err := checkOffer(o); err != nil {
		return MaterialProof{}, err
	}
	paid := cloudlanding.Phases{LiquidKg: endpoint.LiquidKg, IceKg: endpoint.IceKg}
	if !nonnegative(paid) || paid.LiquidKg > o.Request.LiquidKg || paid.IceKg > o.Request.IceKg || before.SoilLiquidKg < 0 || before.Snow.Kg < 0 || applied.RunoffKg < 0 || applied.Stock.Carry != before.Carry || applied.Stock.Snow.ColdJ != before.Snow.ColdJ || applied.Melted != (water.IceSupportParcel{}) || applied.MeltHeatJ != (model.WideJ{}) || applied.ConductionJ != (model.WideJ{}) {
		return MaterialProof{}, fmt.Errorf("C fallout audit: bare receiver borrowed ordinary heat/carry or an unauthorized extra slot")
	}
	capacity := product(o.AreaM2, 150)
	if num(before.SoilLiquidKg).Cmp(capacity) > 0 {
		return MaterialProof{}, fmt.Errorf("C fallout audit: original bare soil already exceeds true area")
	}
	total := sum(num(before.SoilLiquidKg), num(paid.LiquidKg))
	soil := new(big.Int).Set(total)
	if soil.Cmp(capacity) > 0 {
		soil.Set(capacity)
	}
	overflow := difference(total, soil)
	if err := equal("bare soil individual inventory", num(applied.Stock.SoilLiquidKg), soil); err != nil {
		return MaterialProof{}, err
	}
	if err := equal("bare explicit cloud runoff", num(applied.RunoffKg), overflow); err != nil {
		return MaterialProof{}, err
	}
	if err := equal("bare cloud-snow individual inventory", num(applied.Stock.Snow.Kg), sum(num(before.Snow.Kg), num(paid.IceKg))); err != nil {
		return MaterialProof{}, err
	}
	if err := equal("bare received solid reference enthalpy", words(phaseIntoJ), product(-lf, paid.IceKg)); err != nil {
		return MaterialProof{}, err
	}
	body, err := json.Marshal(struct {
		Cut, Schedule, Site string
		Before              water.DryStateV3
		After               water.DrySettledV3
		L, I                int64
	}{o.OpeningCut, o.ScheduleID, o.SiteID, before, applied, paid.LiquidKg, paid.IceKg})
	if err != nil {
		return MaterialProof{}, err
	}
	id := fmt.Sprintf("bare-cloud/%x", sha256.Sum256(body))
	if endpoint.SiteID != o.SiteID || endpoint.ReceiptID != id || endpoint.ExtraLiquidReceiptID != "" || endpoint.ExtraIceReceiptID != "" {
		return MaterialProof{}, fmt.Errorf("C fallout audit: bare receipt did not bind the actual same-site applied stock")
	}
	return material(o, paid, id, "", "", []string{id})
}

// CheckShelf checks the stock actually CONSUMED by the later ordinary fixed
// support step, not the closing snow difference after melt/SMB/calving. Rain
// enters its exact shelf-top terrain origin; an ocean outlet is not required.
func CheckShelf(o cloudlanding.Offer, support water.IceSupport, before, consumed water.IceSupportStockV3, knownTerrainAreaM2 int64, receipts []cloudlanding.ShelfReceipt, actualCloudIntake []runoff.RunoffInput) (MaterialProof, error) {
	if err := checkOffer(o); err != nil {
		return MaterialProof{}, err
	}
	if support.Kind != water.ShelfIceSupport || support.SourcePoints <= 0 || support.Cell != o.Cell || support.AreaM2 != o.AreaM2 || support.ID != before.SupportID || before.Snow.Kg < 0 {
		return MaterialProof{}, fmt.Errorf("C fallout audit: no proved same-source shelf-top receiver")
	}
	allowed := o.Due
	if !o.ExtraLiquid {
		allowed.LiquidKg = min(allowed.LiquidKg, o.Request.LiquidKg)
	}
	if !o.ExtraIce {
		allowed.IceKg = min(allowed.IceKg, o.Request.IceKg)
	}
	if knownTerrainAreaM2 != support.AreaM2 {
		allowed.LiquidKg = 0
	}
	allowed.IceKg = min(allowed.IceKg, math.MaxInt64-before.Snow.Kg)
	origin := runoff.RunoffOrigin{CellID: o.Cell, Surface: runoff.ShelfTopSurface, IceSupportID: support.ID}
	type group struct {
		id           string
		kg           int64
		solid, extra bool
	}
	groups := []group{{"rain/request", min(allowed.LiquidKg, o.Request.LiquidKg), false, false}, {"snow/request", min(allowed.IceKg, o.Request.IceKg), true, false}, {"rain/extra", max(int64(0), allowed.LiquidKg-o.Request.LiquidKg), false, true}, {"snow/extra", max(int64(0), allowed.IceKg-o.Request.IceKg), true, true}}
	want := make(map[string]cloudlanding.ShelfPosting)
	for _, g := range groups {
		if g.kg == 0 {
			continue
		}
		p := cloudlanding.ShelfPosting{ReceiptID: landingID(o) + "/shelf/" + g.id, Extra: g.extra}
		if g.solid {
			p.Snow.Kg = g.kg
		} else {
			p.Rain = runoff.RunoffInput{From: origin, Parcel: runoff.Liquid{Kg: g.kg}}
		}
		want[p.ReceiptID] = p
	}
	if len(receipts) != len(want) {
		return MaterialProof{}, fmt.Errorf("C fallout audit: shelf actual receiving groups incomplete")
	}
	paid, extra := cloudlanding.Phases{}, cloudlanding.Phases{}
	var ids []string
	for _, r := range receipts {
		p, ok := want[r.ReceiptID]
		if !ok || r.ShelfPosting != p {
			return MaterialProof{}, fmt.Errorf("C fallout audit: shelf receiver changed node/origin/phase or reused a group")
		}
		delete(want, r.ReceiptID)
		if !r.Accepted {
			continue
		}
		paid.LiquidKg += p.Rain.Parcel.Kg
		paid.IceKg += p.Snow.Kg
		ids = append(ids, p.ReceiptID)
		if p.Extra {
			extra.LiquidKg += p.Rain.Parcel.Kg
			extra.IceKg += p.Snow.Kg
		}
	}
	expected := before
	mass := sum(num(before.Snow.Kg), num(paid.IceKg))
	if !mass.IsInt64() {
		return MaterialProof{}, fmt.Errorf("C fallout audit: shelf snow cannot represent accepted old cloud")
	}
	expected.Snow.Kg = mass.Int64()
	if consumed != expected {
		return MaterialProof{}, fmt.Errorf("C fallout audit: ordinary shelf step did not consume exactly the same old-cloud snow/cold/carry")
	}
	if paid.LiquidKg == 0 {
		if len(actualCloudIntake) != 0 {
			return MaterialProof{}, fmt.Errorf("C fallout audit: refused shelf rain acquired a terrain intake")
		}
	} else if len(actualCloudIntake) != 1 || actualCloudIntake[0] != (runoff.RunoffInput{From: origin, Parcel: runoff.Liquid{Kg: paid.LiquidKg}}) {
		return MaterialProof{}, fmt.Errorf("C fallout audit: actual shelf cloud rain intake missing or directed below the shelf")
	}
	if paid.LiquidKg-o.Request.LiquidKg > extra.LiquidKg || paid.IceKg-o.Request.IceKg > extra.IceKg {
		return MaterialProof{}, fmt.Errorf("C fallout audit: shelf surplus has no independent actual accepted phase group")
	}
	return material(o, paid, landingID(o)+"/material", landingID(o)+"/extra-liquid", landingID(o)+"/extra-solid", ids)
}
