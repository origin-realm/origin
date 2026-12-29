package star

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/solar/sf3"
)

// PepComparison reports B23 model fluxes and four pep flux estimates on the
// same profile. PPWeightInRange is a fraction; SFIII20InRange is a contribution
// to SFIII20 in flux units, not an estimate renormalized to the interval.
type PepComparison struct {
	Schema          string  `json:"schema"`
	Reference       string  `json:"reference"`
	Unit            string  `json:"unit"`
	Points          int     `json:"points"`
	PP              float64 `json:"b23_pp_model_flux"`
	B23Pep          float64 `json:"b23_pep_model_flux"`
	SFIII20         float64 `json:"sf_iii_eq20_full_profile_pep_flux"`
	BM6932          float64 `json:"bahcall_may_1969_eq32_full_profile_pep_flux"`
	BM6930          float64 `json:"bahcall_may_1969_eq30_full_profile_pep_flux"`
	BracketSwap     float64 `json:"sf_iii_eq20_bracket_swap_full_profile_pep_flux"`
	PPWeightInRange float64 `json:"pp_weight_fraction_t6_gt_10_lt_16"`
	SFIII20InRange  float64 `json:"sf_iii_eq20_pep_flux_contribution_t6_gt_10_lt_16"`
	Scope           string  `json:"scope"`
}

// CompareB23Pep applies published and sensitivity-test pep/pp ratios to the
// embedded B23 AAG21 v1.2 solar model without running or refitting the solver.
func CompareB23Pep() (PepComparison, error) {
	model, err := sf3.Load()
	if err != nil {
		return PepComparison{}, fmt.Errorf("B23 pep comparison: %w", err)
	}
	return integrateB23Pep(model)
}

func integrateB23Pep(model sf3.Model) (PepComparison, error) {
	if len(model.Points) < 2 || !(model.Flux[0] > 0) || !(model.Flux[1] > 0) {
		return PepComparison{}, fmt.Errorf("B23 pep comparison: missing profile or model fluxes")
	}
	out := PepComparison{
		Schema:    "origin.solar.pep/v1",
		Reference: "B23 AAG21 v1.2, Herrera & Serenelli, https://doi.org/10.5281/zenodo.10822316, CC BY 4.0",
		Unit:      "cm^-2 s^-1",
		Points:    len(model.Points),
		PP:        model.Flux[0],
		B23Pep:    model.Flux[1],
		Scope: "Model comparison, not an observation or a refit. Four estimates integrate local pep/pp ratios over the full B23 profile, including extrapolation outside 10<T6<16 (T6 in MK). " +
			"Trapezoidal weights in r/R use nonnegative B23 pp production, and estimates are scaled by the B23 model pp flux. " +
			"SF-III uses electron density n_e/N_A in cgs; Bahcall–May uses mass density in g/cm^3. " +
			"The strictly in-range pp weight fraction and SF-III eq. (20) pep flux contribution both use the full-profile pp weight denominator, with no renormalization to the interval. " +
			"The bracket swap changes only 1+0.02*(T6-16) to 1+0.02*T6 and is a sensitivity check.",
	}

	var totalWeight float64
	for i, point := range model.Points {
		t6 := point.Temperature / 1e6
		if !(t6 > 0) || i > 0 && !(point.Radius > model.Points[i-1].Radius) {
			return PepComparison{}, fmt.Errorf("B23 pep comparison: invalid temperature or radius at profile point %d", i)
		}

		// Each of the two adjacent trapezoids contributes half its width.
		left := model.Points[max(0, i-1)].Radius
		right := model.Points[min(i+1, len(model.Points)-1)].Radius
		weight := max(0, point.Source[0]) * (right - left) / 2
		totalWeight += weight

		// Load already gives electron density n_e/N_A in cgs as eq. (20) requires.
		sfIII20 := pepRatioSF3(t6, point.ElectronDensity)
		publishedBracket := 1 + .02*(t6-16)
		alternativeBracket := 1 + .02*t6
		sqrtT6 := math.Sqrt(t6)
		// Load gives density in kg/m^3; the Bahcall–May expressions use g/cm^3.
		bmDensityFactor := (point.Density / 1000) * (1 + point.X) / sqrtT6

		out.SFIII20 += weight * sfIII20
		out.BM6932 += weight * (5.51e-5 * bmDensityFactor * alternativeBracket)
		out.BM6930 += weight * (5.35e-5 * bmDensityFactor * pepCaptureIntegralBM69(2/sqrtT6))
		out.BracketSwap += weight * (sfIII20 / publishedBracket * alternativeBracket)
		if 10 < t6 && t6 < 16 {
			out.PPWeightInRange += weight
			out.SFIII20InRange += weight * sfIII20
		}
	}
	if !(totalWeight > 0) || math.IsInf(totalWeight, 0) {
		return PepComparison{}, fmt.Errorf("B23 pep comparison: invalid total pp production weight")
	}

	fluxScale := out.PP / totalWeight
	out.SFIII20 *= fluxScale
	out.BM6932 *= fluxScale
	out.BM6930 *= fluxScale
	out.BracketSwap *= fluxScale
	out.PPWeightInRange /= totalWeight
	out.SFIII20InRange *= fluxScale
	return out, nil
}

// pepCaptureIntegralBM69 evaluates the Bahcall–May eq. (29b) integral
// used in eq. (30), with x=u². The exp(-x) tail beyond x=36 is omitted.
func pepCaptureIntegralBM69(beta float64) float64 {
	const intervals = 256
	const step = 6.0 / intervals
	integrand := func(u float64) float64 {
		return 2 * u * math.Exp(-u*u) / -math.Expm1(-2.50*beta/u)
	}

	// At u=0 the transformed integrand tends to zero.
	sum := integrand(6)
	for i := 1; i < intervals; i++ {
		coefficient := float64(2 + 2*(i%2))
		sum += coefficient * integrand(step*float64(i))
	}
	return sum * step / 3
}
