package v2audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

// checkMarineEvap is the V2-03 face-ownership check. Its footprint comes from
// opening mass and exact open-sea area, never from the producer's paid flux.
func checkMarineEvap(cell model.Cell, opening model.WaterState, step model.V2CellTrace) error {
	p, r := step.Emitted, step.Settled.MarineEvap
	open := openArea(cell)
	if open == 0 {
		if p.MarineEvap != (model.V2MarineEvap{}) || r != (model.V2MarineEvap{}) || p.MarineEvapGrants != (model.MarineEvapGrants{}) {
			return fmt.Errorf("marine vapor face exists without an exposed sea surface")
		}
		return nil
	}
	if !p.SplitMarineEvap {
		return fmt.Errorf("V2-03 exposed sea requires separately owned open-water and ice-skin evaporation")
	}
	denominator := product(open, 900)
	numerator := integer(opening.SeaIceKg)
	if numerator.Cmp(denominator) > 0 {
		numerator.Set(denominator)
	}
	g, f := p.MarineEvapGrants, p.MarineEvap
	if numerator.Cmp(integer(g.IceAreaNumerator900)) != 0 || f.IceAreaNumerator900 != g.IceAreaNumerator900 || r.IceAreaNumerator900 != g.IceAreaNumerator900 {
		return fmt.Errorf("marine evaporation footprint is not min(opening sea ice kg, 900 × true open-sea m²)")
	}
	if numerator.Sign() > 0 && g.IceSkinMK <= 0 {
		return fmt.Errorf("covered marine vapor face has no actual ice-skin temperature")
	}
	for _, grant := range []model.Energy{g.IceSkinCooling, g.OpenWaterCooling} {
		if err := canonicalEnergy(grant, cell.AreaM2); err != nil {
			return err
		}
		if energy(grant, cell.AreaM2).Sign() < 0 {
			return fmt.Errorf("negative per-face marine evaporation heat allowance")
		}
	}
	for _, value := range []model.V2MarineEvap{f, r} {
		for _, quantity := range marineQuantities(value) {
			if quantity < 0 {
				return fmt.Errorf("negative marine per-face request, payment or unmet quantity")
			}
		}
	}
	request := p.Day.Flux.RequestedEvapKg
	if request == -1<<63 {
		return fmt.Errorf("marine request magnitude exceeds int64")
	}
	magnitude := request
	if magnitude < 0 {
		magnitude = -magnitude
	}
	seaRequest, err := exposedRequest(magnitude, cell)
	if err != nil {
		return err
	}
	iceRequest, err := marineShare(seaRequest, numerator, denominator)
	if err != nil {
		return err
	}
	want := model.V2MarineEvap{IceAreaNumerator900: g.IceAreaNumerator900}
	if request >= 0 {
		want.OpenRequestedKg, want.IceRequestedKg = seaRequest-iceRequest, iceRequest
	} else {
		want.OpenDewRequestedKg, want.IceDewRequestedKg = seaRequest-iceRequest, iceRequest
	}
	openStock, err := marineShare(opening.OceanLiquidKg, sub(denominator, numerator), product(cell.OceanAreaM2(), 900))
	if err != nil {
		return err
	}
	if want.OpenPaidKg, want.OpenUnmetWaterKg, want.OpenUnmetHeatKg, err = facePayment(want.OpenRequestedKg, openStock, g.OpenWaterCooling, model.VaporizationJPerKg, cell.AreaM2); err != nil {
		return err
	}
	if want.IcePaidKg, want.IceUnmetWaterKg, want.IceUnmetHeatKg, err = facePayment(want.IceRequestedKg, opening.SeaIceKg, g.IceSkinCooling, model.VaporizationJPerKg+model.FusionJPerKg, cell.AreaM2); err != nil {
		return err
	}
	if f != want {
		return fmt.Errorf("prepared marine requests/payments/unmet terms do not match independently area-split sources and heat windows: got %+v, want %+v", f, want)
	}
	if p.Day.Flux.OceanLiquidEvapKg != want.OpenPaidKg || p.Day.Flux.SeaIceEvapKg != want.IcePaidKg {
		return fmt.Errorf("prepared open-water or ice-skin payment was charged to another water source")
	}
	marineDew, err := exposedRequest(step.Settled.Paid.DewKg, cell)
	if err != nil {
		return err
	}
	want.IceDewPaidKg, err = marineShare(marineDew, numerator, denominator)
	if err != nil {
		return err
	}
	want.OpenDewPaidKg = marineDew - want.IceDewPaidKg
	if want.IceDewPaidKg > want.IceDewRequestedKg || want.OpenDewPaidKg > want.OpenDewRequestedKg {
		return fmt.Errorf("paid marine condensation exceeded its own face request")
	}
	if want.IceDewPaidKg > 0 {
		if g.IceSkinMK < 273_150 {
			want.IceFrostKg = want.IceDewPaidKg
		}
	}
	if want.OpenDewPaidKg > 0 {
		if step.SettlementTemp.SeaMK <= 0 {
			return fmt.Errorf("paid open-water condensation lacks its actual settlement temperature")
		}
		if step.SettlementTemp.SeaMK < 271_350 {
			want.OpenFrostKg = want.OpenDewPaidKg
		}
	}
	if r != want {
		return fmt.Errorf("settled marine condensation/payment does not retain its own opening face and actual skin/mixed-layer phase: got %+v, want %+v", r, want)
	}
	frost := add(integer(want.OpenFrostKg), integer(want.IceFrostKg))
	dew := sub(add(integer(want.OpenDewPaidKg), integer(want.IceDewPaidKg)), frost)
	if err := equal("settled liquid marine vapor source", integer(step.Settled.Day.Flux.OceanLiquidEvapKg), sub(integer(want.OpenPaidKg), dew)); err != nil {
		return err
	}
	return equal("settled solid marine vapor source", integer(step.Settled.Day.Flux.SeaIceEvapKg), sub(integer(want.IcePaidKg), frost))
}

func marineQuantities(f model.V2MarineEvap) []int64 {
	return []int64{f.IceAreaNumerator900, f.OpenRequestedKg, f.IceRequestedKg, f.OpenPaidKg, f.IcePaidKg,
		f.OpenUnmetWaterKg, f.IceUnmetWaterKg, f.OpenUnmetHeatKg, f.IceUnmetHeatKg,
		f.OpenDewRequestedKg, f.IceDewRequestedKg, f.OpenDewPaidKg, f.IceDewPaidKg, f.OpenFrostKg, f.IceFrostKg}
}

// The prefix quantization assigns covered surfaces first, so the exposed sea
// receives the exact residual. This is not rounding each area independently.
func exposedRequest(total int64, cell model.Cell) (int64, error) {
	covered, err := marineShare(total, integer(cell.AreaM2-openArea(cell)), integer(cell.AreaM2))
	return total - covered, err
}

func marineShare(total int64, numerator, denominator *big.Int) (int64, error) {
	if total < 0 || numerator.Sign() < 0 || denominator.Sign() <= 0 || numerator.Cmp(denominator) > 0 {
		return 0, fmt.Errorf("invalid exact marine area or source share")
	}
	q := new(big.Int).Quo(new(big.Int).Mul(integer(total), numerator), denominator)
	if !q.IsInt64() {
		return 0, fmt.Errorf("marine area-split quantity exceeds int64")
	}
	return q.Int64(), nil
}

func facePayment(request, available int64, grant model.Energy, joulesPerKg, area int64) (paid, unmetWater, unmetHeat int64, err error) {
	if request < 0 || available < 0 || joulesPerKg <= 0 {
		return 0, 0, 0, fmt.Errorf("invalid marine source request or stock")
	}
	stockBound := min(request, available)
	thermal := new(big.Int).Quo(energy(grant, area), integer(joulesPerKg))
	if thermal.Sign() < 0 {
		return 0, 0, 0, fmt.Errorf("negative marine evaporation thermal allowance")
	}
	paid = stockBound
	if thermal.Cmp(integer(paid)) < 0 {
		paid = thermal.Int64()
	}
	return paid, request - stockBound, stockBound - paid, nil
}
