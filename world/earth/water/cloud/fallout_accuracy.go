package cloud

import (
	"errors"
	"math"
)

// FrozenFalloutComparison reports modeled fractions removed from the opening
// stock at one fixed rate, not fractions actually received or observed.
// ExactFraction is the analytic continuous decay result rounded to float64.
// The shortfalls are absolute fraction differences from that model, not
// relative errors. They can be positive even when the respective fractions
// round to the same float64, but can themselves underflow to zero.
type FrozenFalloutComparison struct {
	SingleStepFraction  float64
	RefinedFraction     float64
	ExactFraction       float64
	SingleStepShortfall float64
	RefinedShortfall    float64
}

// CompareFrozenFallout compares one backward-Euler step, substeps equal
// backward-Euler steps, and continuous decay over the same window in seconds.
// The caller supplies a frozen rate in inverse seconds. This is a model
// comparison without replenishment, rejected fallout, or thermal or phase
// feedback; it neither predicts observed fallout nor changes the daily recipe.
//
// The rate and window must be finite and nonnegative, and substeps must be
// positive. An actual zero rate or window gives all zeros. A product that
// overflows or rounds from positive to zero is rejected.
func CompareFrozenFallout(ratePerSecond, windowSeconds float64, substeps uint32) (FrozenFalloutComparison, error) {
	if substeps == 0 {
		return FrozenFalloutComparison{}, errors.New("cloud fallout comparison: substeps must be positive")
	}
	if !finite(ratePerSecond) || ratePerSecond < 0 || !finite(windowSeconds) || windowSeconds < 0 {
		return FrozenFalloutComparison{}, errors.New("cloud fallout comparison: rate and window must be finite and nonnegative")
	}
	if ratePerSecond == 0 || windowSeconds == 0 {
		return FrozenFalloutComparison{}, nil
	}

	x := ratePerSecond * windowSeconds
	if !finite(x) || x == 0 {
		return FrozenFalloutComparison{}, errors.New("cloud fallout comparison: rate times window overflows or rounds to zero")
	}

	singleExponent, singleLag := frozenFalloutDecay(x, 1)
	comparison := FrozenFalloutComparison{
		SingleStepFraction:  x / (1 + x), // Match the daily forecast's expression.
		ExactFraction:       -math.Expm1(-x),
		SingleStepShortfall: frozenFalloutShortfall(singleExponent, singleLag),
	}
	comparison.RefinedFraction = comparison.SingleStepFraction
	comparison.RefinedShortfall = comparison.SingleStepShortfall
	if substeps > 1 {
		refinedExponent, refinedLag := frozenFalloutDecay(x, substeps)
		comparison.RefinedFraction = -math.Expm1(-refinedExponent)
		comparison.RefinedShortfall = frozenFalloutShortfall(refinedExponent, refinedLag)
	}
	return comparison, nil
}

// frozenFalloutDecay gives the effective BE decay exponent and its lag behind
// the exact exponent x.
func frozenFalloutDecay(x float64, substeps uint32) (exponent, lag float64) {
	steps := float64(substeps)
	step := x / steps
	if step > 1.0/32 {
		exponent = steps * math.Log1p(step)
		return exponent, x - exponent
	}

	// For small step, subtracting steps*Log1p(step) from x loses the lag.
	// Expand it as x*step*(1/2 - step/3 + step²/4 - ...). At step <= 1/32,
	// the omitted terms change the parenthesized factor by less than 3e-18.
	factor := 1.0 / 12
	for term := 11; term >= 2; term-- {
		factor = 1/float64(term) - step*factor
	}
	lag = (x * factor) * step
	// This also keeps a tiny positive x intact if x/substeps rounds to zero.
	return x - lag, lag
}

func frozenFalloutShortfall(exponent, lag float64) float64 {
	// Subtract survival fractions without cancellation. Apply exp(-exponent)
	// in two halves so a subnormal survival does not round before scaling.
	halfSurvival := math.Exp(-exponent / 2)
	return halfSurvival * (halfSurvival * -math.Expm1(-lag))
}
