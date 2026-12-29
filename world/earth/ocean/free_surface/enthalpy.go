package freesurface

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	cpNumerator   = 16_359 // cp_FE = 16359/4 J/(kg K).
	cpDenominator = 4
)

// Initial50MIntoReference converts a fixed 50 m opening absolute-K sensible
// store to the liquid-at-0°C reference by an exact integer offset. It is not
// a migration for old worlds whose liquid stock has already drifted.
func Initial50MIntoReference(absoluteJ model.WideJ, areaM2, liquidKg int64) (model.WideJ, error) {
	const initialKgM2 = EffectiveDepthM * FreshwaterDensityKgM3
	if areaM2 <= 0 || areaM2 > math.MaxInt64/initialKgM2 || liquidKg != areaM2*initialKgM2 ||
		absoluteJ.High < 0 {
		return model.WideJ{}, fmt.Errorf("free surface: conversion requires the matching 50 m opening stock")
	}
	offset := sensibleProduct(liquidKg, SensibleReferenceMK)
	return model.WideJFromBig(new(big.Int).Sub(absoluteJ.BigInt(), offset))
}

// SensibleAtTemperature returns signed integer sensible joules relative to
// liquid at 273.15 K. Only fractional joules are truncated toward zero.
func SensibleAtTemperature(liquidKg, temperatureMK int64) (model.WideJ, error) {
	if liquidKg < 0 || temperatureMK < 0 {
		return model.WideJ{}, fmt.Errorf("free surface: invalid liquid mass or absolute temperature")
	}
	return model.WideJFromBig(sensibleProduct(liquidKg, temperatureMK-SensibleReferenceMK))
}

func sensibleProduct(liquidKg, deltaMK int64) *big.Int {
	value := new(big.Int).Mul(big.NewInt(liquidKg), big.NewInt(cpNumerator))
	value.Mul(value, big.NewInt(deltaMK))
	return value.Quo(value, big.NewInt(cpDenominator*1000))
}

// LiquidTemperatureMK uses the current liquid stock, not a fixed heat capacity.
// An empty liquid node has no temperature and must not retain sensible heat.
func LiquidTemperatureMK(stock NodeState) (temperature float64, present bool) {
	if stock.LiquidKg <= 0 {
		return 0, false
	}
	heat, _ := new(big.Float).SetInt(stock.LiquidSensibleJ.BigInt()).Float64()
	return SensibleReferenceMK + heat/(SensibleCpJPerKgK*float64(stock.LiquidKg))*1000, true
}

// SeaTemperatureMK is the discrete thermal interface for the future
// dynamic wet-layer solver. It rounds absolute temperature to the nearest
// mK. Zero liquid has no temperature and is returned as (0,nil) only with
// zero sensible heat; callers use liquid occupancy to decide presence.
func SeaTemperatureMK(liquidKg int64, sensible model.WideJ) (int32, error) {
	if liquidKg == 0 && sensible == (model.WideJ{}) {
		return 0, nil
	}
	if liquidKg <= 0 {
		return 0, fmt.Errorf("free surface: sensible heat has no liquid heat capacity")
	}
	denominator := new(big.Int).Mul(big.NewInt(liquidKg), big.NewInt(cpNumerator))
	numerator := new(big.Int).Mul(sensible.BigInt(), big.NewInt(cpDenominator*1000))
	numerator.Add(numerator, new(big.Int).Mul(denominator, big.NewInt(SensibleReferenceMK)))
	if numerator.Sign() < 0 {
		return 0, fmt.Errorf("free surface: sensible heat implies negative absolute temperature")
	}
	var rounded, remainder big.Int
	rounded.QuoRem(numerator, denominator, &remainder)
	if remainder.Lsh(&remainder, 1).Cmp(denominator) >= 0 {
		rounded.Add(&rounded, big.NewInt(1))
	}
	if !rounded.IsInt64() || rounded.Int64() > math.MaxInt32 {
		return 0, fmt.Errorf("free surface: temperature out of representable range")
	}
	return int32(rounded.Int64()), nil
}
