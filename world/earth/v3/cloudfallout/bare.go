package cloudfallout

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// ApplyBare computes actual in-memory same-site receiver inventories. This
// is provisional inside the ONE enclosing native day, not an intermediate
// native ACK. A rejected day adopts neither the cloud debit nor the receiver.
// Fixed/wet/extra have no receiving authority in this identity: accept zero.
func ApplyBare(p Plan) (Applied, error) {
	if p.opening.Identity.LandingPolicyID != LandingPolicy {
		return Applied{}, fmt.Errorf("C fallout: full profile must use full receiver transaction, not bare-only year")
	}
	return applyBareSeed(p)
}
func applyBareSeed(p Plan) (Applied, error) {
	if !p.valid {
		return Applied{}, fmt.Errorf("C fallout: missing sealed finite old-cloud plan")
	}
	a := Applied{valid: true, plan: p, core: cloneCore(p.seam.Core), cells: make([]CellFallTrace, len(p.traces))}
	for cell, t0 := range p.traces {
		t := t0
		t.Offers = slices.Clone(t0.Offers)
		t.Landings = nil
		ack := cloud.ScheduledFalloutReceiptV3{OpeningCut: t.Schedule.OpeningCut, ScheduleID: t.Schedule.ID}
		for _, offer := range t.Offers {
			r := LandingReceipt{OpeningCut: p.seam.OpeningCut, ScheduleID: t.Schedule.ID, SiteID: offer.SiteID, Site: offer.Site}
			switch {
			case offer.Site.Kind != "bare":
				r.BlockedReason = "no actual fixed/wet same-phase receiver slot in bare-only identity"
			case offer.LiquidCeilingKg == 0 && offer.IceCeilingKg == 0:
				r.BlockedReason = "no finite same-site requested-phase amount; extra fallout inactive"
			default:
				before := a.core.Dry[cell].Water
				settled, err := water.SettleDryV3(offer.Site.AreaM2, before, offer.LiquidCeilingKg, 0, water.IceSupportParcel{Kg: offer.IceCeilingKg}, water.IceSupportParcel{}, 0, model.WideJ{}, model.WideJ{})
				if err != nil {
					return Applied{}, fmt.Errorf("C fallout real bare site %s: %w", offer.SiteID, err)
				}
				if settled.Melted != (water.IceSupportParcel{}) || settled.MeltHeatJ != (model.WideJ{}) || settled.ConductionJ != (model.WideJ{}) || settled.Stock.Carry != before.Carry {
					return Applied{}, fmt.Errorf("C fallout: bare pre-receipt spent ordinary heat or changed forcing carry")
				}
				r.Before, r.Applied = before, settled
				r.AcceptedLiquidKg, r.AcceptedIceKg = offer.LiquidCeilingKg, offer.IceCeilingKg
				phase, err := model.WideJFromBig(new(big.Int).Mul(big.NewInt(-model.FusionJPerKg), big.NewInt(r.AcceptedIceKg)))
				if err != nil {
					return Applied{}, err
				}
				r.PhaseIntoReceiverJ = phase
				body, _ := json.Marshal(struct {
					Cut, Schedule, Site string
					Before              water.DryStateV3
					After               water.DrySettledV3
					L, I                int64
				}{r.OpeningCut, r.ScheduleID, r.SiteID, before, settled, r.AcceptedLiquidKg, r.AcceptedIceKg})
				r.ReceiptID = fmt.Sprintf("bare-cloud/%x", sha256.Sum256(body))
				if err := verifyLanding(r); err != nil {
					return Applied{}, err
				}
				a.core.Dry[cell].Water = settled.Stock
				if settled.RunoffKg > 0 {
					a.runoff = append(a.runoff, runoff.RunoffInput{From: runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}, Parcel: runoff.Liquid{Kg: settled.RunoffKg}})
				}
				ack.Endpoints = append(ack.Endpoints, cloud.FalloutEndpointV3{SiteID: r.SiteID, ReceiptID: r.ReceiptID, LiquidKg: r.AcceptedLiquidKg, IceKg: r.AcceptedIceKg})
			}
			t.Landings = append(t.Landings, r)
		}
		settled, err := cloud.SettleFalloutV3(p.plans[cell], ack)
		if err != nil {
			return Applied{}, err
		}
		if settled.State.Sensible != t.Opening.Old.Sensible || settled.State.VaporKg != t.Opening.Old.VaporKg {
			return Applied{}, fmt.Errorf("C fallout: receiver source was paid by vapor or condensation heat again")
		}
		t.Receipt, t.Settled = ack, settled
		for i, payment := range settled.Sites {
			original := t.Offers[i].Original
			a.residual = append(a.residual, ResidualSite{Site: t.Offers[i].Site, SiteID: payment.SiteID, Original: original,
				Vapor: model.WaterV2Demand{RainKg: payment.VaporRainRemainingKg, SnowKg: payment.VaporSnowRemainingKg, DewKg: original.DewKg}, RainCreditKg: payment.RainCreditKg, SnowCreditKg: payment.SnowCreditKg})
		}
		a.cells[cell] = t
	}
	return a, nil
}

func verifyLanding(r LandingReceipt) error {
	if r.Site.Kind != "bare" || r.ReceiptID == "" || r.AcceptedLiquidKg < 0 || r.AcceptedIceKg < 0 || r.Applied.Stock.Carry != r.Before.Carry || r.Applied.Melted != (water.IceSupportParcel{}) || r.Applied.MeltHeatJ != (model.WideJ{}) || r.Applied.ConductionJ != (model.WideJ{}) {
		return fmt.Errorf("C fallout: no actual bare phase receiver")
	}
	soil := new(big.Int).Add(big.NewInt(r.Before.SoilLiquidKg), big.NewInt(r.AcceptedLiquidKg))
	soil.Sub(soil, big.NewInt(r.Applied.RunoffKg))
	snow := new(big.Int).Add(big.NewInt(r.Before.Snow.Kg), big.NewInt(r.AcceptedIceKg))
	phase := new(big.Int).Mul(big.NewInt(-model.FusionJPerKg), big.NewInt(r.AcceptedIceKg))
	if soil.Cmp(big.NewInt(r.Applied.Stock.SoilLiquidKg)) != 0 || snow.Cmp(big.NewInt(r.Applied.Stock.Snow.Kg)) != 0 || r.Applied.Stock.Snow.ColdJ != r.Before.Snow.ColdJ || r.PhaseIntoReceiverJ.BigInt().Cmp(phase) != 0 {
		return fmt.Errorf("C fallout: real bare receiver's each pool/reference enthalpy differs")
	}
	return nil
}

func (a Applied) OrdinaryInput() OrdinaryInput {
	return OrdinaryInput{OpeningCut: a.plan.seam.OpeningCut, BeforePSHA256: a.plan.seam.BeforePSHA256, TargetDay: a.plan.opening.Core.Day + 1, Core: cloneCore(a.core), Requests: slices.Clone(a.residual), RawRequests: slices.Clone(a.plan.seam.Requests), CloudRunoff: slices.Clone(a.runoff)}
}
func (a Applied) CloudRunoff() []runoff.RunoffInput {
	return slices.Clone(a.runoff)
}

func (a Applied) FallTrace() []CellFallTrace {
	out := slices.Clone(a.cells)
	for i := range out {
		out[i].Opening.Requests = slices.Clone(out[i].Opening.Requests)
		out[i].Offers = slices.Clone(out[i].Offers)
		out[i].Landings = slices.Clone(out[i].Landings)
		out[i].Receipt.Endpoints = slices.Clone(out[i].Receipt.Endpoints)
		out[i].Settled.Sites = slices.Clone(out[i].Settled.Sites)
	}
	return out
}
