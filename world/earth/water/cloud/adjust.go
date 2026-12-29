// Package cloud implements a separate diagnostic saturation-closure candidate.
// It is not a driver for an existing archive or a cloud optical model.
package cloud

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const mixedPhaseStartK = 258.15 // cold side of the A1 mixed saturation interval

// ColumnState contains the actual post-forcing vapor and independent clouds.
// Sensible is the same area's air heat; the phase enthalpies are +Lv per kg
// vapor, zero per kg cloud liquid, and -Lf per kg cloud ice.
type ColumnState struct {
	VaporKg, LiquidCloudKg, IceCloudKg int64
	Sensible                           model.Energy
}

// ThermalWindow is real existing sensible headroom supplied by the caller;
// it does not supply heat or change the atmospheric boundary. Rain/Frozen
// receipt permission represents successful delivery to another modeled pool.
type ThermalWindow struct{ Warming, Cooling model.Energy }
type FalloutAcceptance struct{ Liquid, Ice bool }

type PhaseReceipt struct {
	CondensedLiquidKg, DepositedIceKg     int64
	ReEvaporatedLiquidKg, SublimatedIceKg int64
	SensibleDelta                         model.Energy
}

type DiagnosticResult struct {
	State                                 ColumnState
	Phase                                 PhaseReceipt
	FallLiquidKg, FallIceKg               int64
	FallBlockedLiquidKg, FallBlockedIceKg int64
	InitialCapacityKg, FinalCapacityKg    int64
	UnresolvedSupersaturationKg           int64
	UnresolvedReEvaporationKg             int64 // cloud left unable to evaporate before the separate fallout decision
	CapacityAvailable                     bool
}

// Adjust is called after one actual forcing settlement. It never changes or
// retroactively fills the climate P/E request. A thermal root is bracketed in
// whole kilograms with the matching sensible change included while evaluating
// capacity. A conditional fallout uses only already-condensed stock and carries
// its current phase enthalpy, not a second condensation credit.
func Adjust(g ColumnGeometry, before ColumnState, window ThermalWindow, outlet FalloutAcceptance) (DiagnosticResult, error) {
	if err := validateInputs(g, before, window); err != nil {
		return DiagnosticResult{}, err
	}
	result := DiagnosticResult{State: before}
	solver := adjuster{g: g, result: &result, warming: window.Warming, cooling: window.Cooling}
	temperature, err := AirTemperatureK(g, before.Sensible)
	if err != nil {
		return DiagnosticResult{}, err
	}
	if supportedTemperature(temperature) {
		result.InitialCapacityKg, err = CapacityKg(g, before.Sensible)
		if err != nil {
			return DiagnosticResult{}, err
		}
		result.CapacityAvailable = true
		switch {
		case before.VaporKg > result.InitialCapacityKg:
			err = solver.removeSupersaturation(temperature)
		case before.VaporKg < result.InitialCapacityKg:
			err = solver.reEvaporate()
		}
		if err != nil {
			return DiagnosticResult{}, err
		}
		result.FinalCapacityKg, err = CapacityKg(g, result.State.Sensible)
		if err != nil {
			return DiagnosticResult{}, err
		}
		result.UnresolvedSupersaturationKg = max(0, result.State.VaporKg-result.FinalCapacityKg)
		gap := max(0, result.FinalCapacityKg-result.State.VaporKg)
		result.UnresolvedReEvaporationKg = min(gap, result.State.LiquidCloudKg+result.State.IceCloudKg)
	}
	if outlet.Liquid {
		result.FallLiquidKg, result.State.LiquidCloudKg = result.State.LiquidCloudKg, 0
	} else {
		result.FallBlockedLiquidKg = result.State.LiquidCloudKg
	}
	if outlet.Ice {
		result.FallIceKg, result.State.IceCloudKg = result.State.IceCloudKg, 0
	} else {
		result.FallBlockedIceKg = result.State.IceCloudKg
	}
	return result, nil
}

type adjuster struct {
	g                ColumnGeometry
	result           *DiagnosticResult
	warming, cooling model.Energy
}

type phase uint8

const (
	liquidCloud phase = iota
	iceCloud
)

func (p phase) latent() int64 {
	if p == iceCloud {
		return model.VaporizationJPerKg + model.FusionJPerKg
	}
	return model.VaporizationJPerKg
}

func (a *adjuster) removeSupersaturation(temperature float64) error {
	if temperature < mixedPhaseStartK {
		if err := a.condense(iceCloud, mixedPhaseStartK); err != nil {
			return err
		}
		// Enter the warm-side (liquid/supercooled-liquid candidate) only
		// when one whole kg of the next liquid phase would reach -15 C.
		// An unrelated tighter thermal budget cannot trigger a phase swap.
		next, err := a.trialHeat(1, liquidCloud.latent())
		if err != nil {
			return err
		}
		afterNext, err := AirTemperatureK(a.g, next)
		if err != nil {
			return err
		}
		if afterNext < mixedPhaseStartK {
			return nil
		}
	}
	return a.condense(liquidCloud, MaxSupportedAirK)
}

func (a *adjuster) condense(p phase, highestK float64) error {
	vapor := a.result.State.VaporKg
	current, err := CapacityKg(a.g, a.result.State.Sensible)
	if err != nil || vapor <= current {
		return err
	}
	unit := p.latent()
	limit, err := model.MassFromEnergy(a.warming, unit, a.g.AreaM2)
	if err != nil {
		return err
	}
	limit = min(vapor, limit)
	limit, err = maxTrue(limit, func(amount int64) (bool, error) {
		heat, err := a.trialHeat(amount, unit)
		if err != nil {
			return false, err
		}
		t, err := AirTemperatureK(a.g, heat)
		return err == nil && supportedTemperature(t) && t <= highestK, err
	})
	if err != nil {
		return err
	}
	enough := func(amount int64) (bool, error) {
		capacity, err := a.trialCapacity(amount, unit)
		return vapor-amount <= capacity, err
	}
	chosen := limit
	ok, err := enough(limit)
	if err != nil {
		return err
	}
	if ok {
		chosen, err = minTrue(limit, enough)
		if err != nil {
			return err
		}
	}
	return a.apply(p, chosen)
}

func (a *adjuster) reEvaporate() error {
	// Expose the phase ordering rather than assuming a measured liquid/ice
	// partition: pay the existing liquid, then the existing solid reservoir.
	if err := a.evaporate(liquidCloud, a.result.State.LiquidCloudKg); err != nil {
		return err
	}
	return a.evaporate(iceCloud, a.result.State.IceCloudKg)
}

func (a *adjuster) evaporate(p phase, stock int64) error {
	if stock == 0 {
		return nil
	}
	unit := p.latent()
	limit, err := model.MassFromEnergy(a.cooling, unit, a.g.AreaM2)
	if err != nil {
		return err
	}
	limit = min(stock, limit)
	chosen, err := maxTrue(limit, func(amount int64) (bool, error) {
		heat, err := a.trialHeat(-amount, unit)
		if err != nil {
			return false, err
		}
		t, err := AirTemperatureK(a.g, heat)
		if err != nil || !supportedTemperature(t) {
			return false, err
		}
		capacity, err := CapacityKg(a.g, heat)
		return a.result.State.VaporKg+amount <= capacity, err
	})
	if err != nil {
		return err
	}
	return a.apply(p, -chosen)
}

func (a *adjuster) trialHeat(amount, unit int64) (model.Energy, error) {
	delta, err := model.EnergyProduct(amount, unit, a.g.AreaM2)
	if err != nil {
		return model.Energy{}, err
	}
	return model.AddEnergy(a.result.State.Sensible, delta, a.g.AreaM2)
}

func (a *adjuster) trialCapacity(amount, unit int64) (int64, error) {
	heat, err := a.trialHeat(amount, unit)
	if err != nil {
		return 0, err
	}
	return CapacityKg(a.g, heat)
}

func (a *adjuster) apply(p phase, amount int64) error {
	if amount == 0 {
		return nil
	}
	s, phaseResult := &a.result.State, &a.result.Phase
	progress, err := model.EnergyProduct(amount, p.latent(), a.g.AreaM2)
	if err != nil {
		return err
	}
	s.Sensible, err = model.AddEnergy(s.Sensible, progress, a.g.AreaM2)
	if err != nil {
		return err
	}
	phaseResult.SensibleDelta, err = model.AddEnergy(phaseResult.SensibleDelta, progress, a.g.AreaM2)
	if err != nil {
		return err
	}
	s.VaporKg -= amount
	if p == iceCloud {
		s.IceCloudKg += amount
		phaseResult.DepositedIceKg += max(0, amount)
		phaseResult.SublimatedIceKg += max(0, -amount)
	} else {
		s.LiquidCloudKg += amount
		phaseResult.CondensedLiquidKg += max(0, amount)
		phaseResult.ReEvaporatedLiquidKg += max(0, -amount)
	}
	if amount > 0 {
		return spendEnergy(&a.warming, amount, p.latent(), a.g.AreaM2)
	}
	return spendEnergy(&a.cooling, -amount, p.latent(), a.g.AreaM2)
}

func spendEnergy(budget *model.Energy, mass, unit, area int64) error {
	debit, err := model.EnergyProduct(-mass, unit, area)
	if err != nil {
		return err
	}
	*budget, err = model.AddEnergy(*budget, debit, area)
	return err
}

func supportedTemperature(t float64) bool { return t >= MinSupportedAirK && t < MaxSupportedAirK }

func validateInputs(g ColumnGeometry, state ColumnState, window ThermalWindow) error {
	if g.AreaM2 <= 0 || state.VaporKg < 0 || state.LiquidCloudKg < 0 || state.IceCloudKg < 0 ||
		state.VaporKg > math.MaxInt64-state.LiquidCloudKg ||
		state.VaporKg+state.LiquidCloudKg > math.MaxInt64-state.IceCloudKg {
		return fmt.Errorf("cloud: invalid column water stock")
	}
	for _, w := range [...]model.Energy{window.Warming, window.Cooling} {
		if w.Jm2 < 0 || w.RemJ < 0 || w.RemJ >= g.AreaM2 {
			return fmt.Errorf("cloud: invalid thermal headroom")
		}
	}
	return nil
}

// maxTrue requires a downward-closed predicate with true at zero, or an
// entirely false predicate (zero kg is the only safe fallback).
func maxTrue(limit int64, ok func(int64) (bool, error)) (int64, error) {
	lo, hi := int64(0), limit
	for lo < hi {
		mid := lo + (hi-lo)/2 + (hi-lo)%2
		valid, err := ok(mid)
		if err != nil {
			return 0, err
		}
		if valid {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo, nil
}

// minTrue requires an upward-closed predicate with true at limit.
func minTrue(limit int64, ok func(int64) (bool, error)) (int64, error) {
	lo, hi := int64(0), limit
	for lo < hi {
		mid := lo + (hi-lo)/2
		valid, err := ok(mid)
		if err != nil {
			return 0, err
		}
		if valid {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo, nil
}
