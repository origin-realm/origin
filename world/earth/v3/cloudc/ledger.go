package cloudc

import (
	"fmt"
	"maps"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

func signed(a, b int64) *big.Int            { return new(big.Int).Sub(big.NewInt(a), big.NewInt(b)) }
func times(a *big.Int, unit int64) *big.Int { return new(big.Int).Mul(a, big.NewInt(unit)) }

func verifyCell(area int64, before cloud.ColumnState, r cloud.DiagnosticResult) error {
	p, after := r.Phase, r.State
	if before.VaporKg < 0 || before.LiquidCloudKg < 0 || before.IceCloudKg < 0 || after.VaporKg < 0 || after.LiquidCloudKg < 0 || after.IceCloudKg < 0 ||
		min(p.CondensedLiquidKg, p.DepositedIceKg, p.ReEvaporatedLiquidKg, p.SublimatedIceKg) < 0 || r.FallLiquidKg != 0 || r.FallIceKg != 0 ||
		r.FallBlockedLiquidKg != after.LiquidCloudKg || r.FallBlockedIceKg != after.IceCloudKg {
		return fmt.Errorf("C compose: invalid phase endpoint or unbacked fallout")
	}
	liquid := signed(p.CondensedLiquidKg, p.ReEvaporatedLiquidKg)
	ice := signed(p.DepositedIceKg, p.SublimatedIceKg)
	if signed(after.VaporKg, before.VaporKg).Cmp(new(big.Int).Neg(new(big.Int).Add(liquid, ice))) != 0 ||
		signed(after.LiquidCloudKg, before.LiquidCloudKg).Cmp(liquid) != 0 || signed(after.IceCloudKg, before.IceCloudKg).Cmp(ice) != 0 {
		return fmt.Errorf("C compose: each actual vapor/liquid-cloud/ice-cloud pool must close")
	}
	oldH, err := wholeJ(before.Sensible, area)
	if err != nil {
		return err
	}
	newH, err := wholeJ(after.Sensible, area)
	if err != nil {
		return err
	}
	claimed, err := wholeJ(p.SensibleDelta, area)
	if err != nil {
		return err
	}
	want := new(big.Int).Add(times(liquid, model.VaporizationJPerKg), times(ice, model.VaporizationJPerKg+model.FusionJPerKg))
	if new(big.Int).Sub(newH, oldH).Cmp(want) != 0 || claimed.Cmp(want) != 0 {
		return fmt.Errorf("C compose: exact actual cloud phase and air-H transfer differ")
	}
	return nil
}

func parseInteger(s string) (*big.Int, error) {
	x, ok := new(big.Int).SetString(s, 10)
	if !ok || x.String() != s {
		return nil, fmt.Errorf("C compose: malformed original B integer ledger")
	}
	return x, nil
}

func extendLedger(base model.Ledger, openingExtra, closingExtra *big.Int) (model.Ledger, error) {
	parts := make([]*big.Int, 5)
	for i, value := range []string{base.Opening, base.Closing, base.In, base.Out, base.Residual} {
		var err error
		parts[i], err = parseInteger(value)
		if err != nil {
			return model.Ledger{}, err
		}
	}
	oldResidual := new(big.Int).Sub(new(big.Int).Add(parts[1], parts[3]), new(big.Int).Add(parts[0], parts[2]))
	if oldResidual.Sign() != 0 || parts[4].Sign() != 0 {
		return model.Ledger{}, fmt.Errorf("C compose: original B ledger did not independently close")
	}
	op := new(big.Int).Add(parts[0], openingExtra)
	cl := new(big.Int).Add(parts[1], closingExtra)
	residual := new(big.Int).Sub(new(big.Int).Add(cl, parts[3]), new(big.Int).Add(op, parts[2]))
	if residual.Sign() != 0 {
		return model.Ledger{}, fmt.Errorf("C compose: combined cloud inventory ledger does not close")
	}
	return model.Ledger{Opening: op.String(), Closing: cl.String(), In: base.In, Out: base.Out, Residual: "0"}, nil
}

func composedBudget(before State, base model.Budget, cells []CellTrace) (model.Budget, error) {
	if len(before.Clouds) != len(cells) || len(before.Core.Dry) != len(cells) {
		return model.Budget{}, fmt.Errorf("C compose: incomplete old cloud inventory")
	}
	old := before.Clouds
	liquidOpen, liquidClose, iceOpen, iceClose := new(big.Int), new(big.Int), new(big.Int), new(big.Int)
	vaporOpen, vaporPostB, vaporClose := new(big.Int), new(big.Int), new(big.Int)
	waterOpen, waterClose, heatOpen, heatClose := new(big.Int), new(big.Int), new(big.Int), new(big.Int)
	cond, dep, evap, sub, deltaAir := new(big.Int), new(big.Int), new(big.Int), new(big.Int), new(big.Int)
	unavailable := int64(0)
	for i, t := range cells {
		liquidOpen.Add(liquidOpen, big.NewInt(old[i].LiquidKg))
		liquidClose.Add(liquidClose, big.NewInt(t.Final.State.LiquidCloudKg))
		iceOpen.Add(iceOpen, big.NewInt(old[i].IceKg))
		iceClose.Add(iceClose, big.NewInt(t.Final.State.IceCloudKg))
		vaporOpen.Add(vaporOpen, big.NewInt(before.Core.Dry[i].VaporKg))
		vaporPostB.Add(vaporPostB, big.NewInt(t.Before.VaporKg))
		vaporClose.Add(vaporClose, big.NewInt(t.Final.State.VaporKg))
		waterOpen.Add(waterOpen, new(big.Int).Add(big.NewInt(old[i].LiquidKg), big.NewInt(old[i].IceKg)))
		waterClose.Add(waterClose, new(big.Int).Add(big.NewInt(t.Final.State.LiquidCloudKg), big.NewInt(t.Final.State.IceCloudKg)))
		waterClose.Add(waterClose, signed(t.Final.State.VaporKg, t.Before.VaporKg))
		heatOpen.Sub(heatOpen, times(big.NewInt(old[i].IceKg), model.FusionJPerKg))
		h0, err := wholeJ(t.Before.Sensible, t.Column.Geometry.AreaM2)
		if err != nil {
			return model.Budget{}, err
		}
		h1, err := wholeJ(t.Final.State.Sensible, t.Column.Geometry.AreaM2)
		if err != nil {
			return model.Budget{}, err
		}
		dh := new(big.Int).Sub(h1, h0)
		deltaAir.Add(deltaAir, dh)
		heatClose.Add(heatClose, dh)
		heatClose.Add(heatClose, times(signed(t.Final.State.VaporKg, t.Before.VaporKg), model.VaporizationJPerKg))
		heatClose.Sub(heatClose, times(big.NewInt(t.Final.State.IceCloudKg), model.FusionJPerKg))
		cond.Add(cond, big.NewInt(t.Final.Phase.CondensedLiquidKg))
		dep.Add(dep, big.NewInt(t.Final.Phase.DepositedIceKg))
		evap.Add(evap, big.NewInt(t.Final.Phase.ReEvaporatedLiquidKg))
		sub.Add(sub, big.NewInt(t.Final.Phase.SublimatedIceKg))
		if !t.Final.CapacityAvailable {
			unavailable++
		}
	}
	water, err := extendLedger(base.Water, waterOpen, waterClose)
	if err != nil {
		return model.Budget{}, err
	}
	heat, err := extendLedger(base.Heat, heatOpen, heatClose)
	if err != nil {
		return model.Budget{}, err
	}
	flora, err := extendLedger(base.Flora, new(big.Int), new(big.Int))
	if err != nil {
		return model.Budget{}, err
	}
	process := maps.Clone(base.Process)
	if process == nil {
		process = make(map[string]string)
	}
	for key := range process {
		if strings.HasPrefix(key, "cloud_c.") {
			return model.Budget{}, fmt.Errorf("C compose: original B process map already contains this separate C identity")
		}
	}
	airWaterOpen := new(big.Int).Add(new(big.Int).Add(new(big.Int).Set(vaporOpen), liquidOpen), iceOpen)
	airWaterPostB := new(big.Int).Add(new(big.Int).Add(new(big.Int).Set(vaporPostB), liquidOpen), iceOpen)
	airWaterClose := new(big.Int).Add(new(big.Int).Add(new(big.Int).Set(vaporClose), liquidClose), iceClose)
	if airWaterPostB.Cmp(airWaterClose) != 0 {
		return model.Budget{}, fmt.Errorf("C compose: no-fallout atmospheric vapor+cloud inventory changed within C")
	}
	for key, value := range map[string]string{
		"cloud_c.opening_liquid_kg": liquidOpen.String(), "cloud_c.closing_liquid_kg": liquidClose.String(),
		"cloud_c.opening_ice_kg": iceOpen.String(), "cloud_c.closing_ice_kg": iceClose.String(),
		"cloud_c.opening_vapor_kg": vaporOpen.String(), "cloud_c.post_b_vapor_kg": vaporPostB.String(), "cloud_c.closing_vapor_kg": vaporClose.String(),
		"cloud_c.opening_vapor_plus_cloud_kg": airWaterOpen.String(), "cloud_c.post_b_vapor_plus_cloud_kg": airWaterPostB.String(), "cloud_c.closing_vapor_plus_cloud_kg": airWaterClose.String(),
		"cloud_c.condensed_liquid_kg": cond.String(), "cloud_c.deposited_ice_kg": dep.String(),
		"cloud_c.reevaporated_liquid_kg": evap.String(), "cloud_c.sublimated_ice_kg": sub.String(),
		"cloud_c.actual_air_delta_j": deltaAir.String(), "cloud_c.fallout_liquid_kg": "0", "cloud_c.fallout_ice_kg": "0",
		"cloud_c.capacity_unavailable_cells": big.NewInt(unavailable).String(),
	} {
		process[key] = value
	}
	return model.Budget{Water: water, Heat: heat, Flora: flora, Process: process}, nil
}
