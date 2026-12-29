package star

import "math"

// Rosseland mean opacity uses three low-order Chebyshev fits to the OPAL
// GN93 grid, not a table lookup. The fit variables are log10(T), the density
// parameter log10(rho)-3*(log10(T)-6), and the mass fractions X and Z.
// The cool, warm, and hot coefficient sets below are the fitted values
// used by the solver. The errors refer only to the fitting grid.
// The original source comment identifies opacity_fit.py as the fitting
// script. It is not included in this source tree.
var (
	// 3.75..4.55, n=119, rms 5.47%, max 15.90%
	cool = [][]float64{
		{1.576643, 2.191381, -0.9403319, 0.2037677, 0.1298471, -0.0703739, -0.0101543, 0.0156943},
		{0.6787725, 0.4102848, 0.1075242, -0.1605848, 0.0067042, 0.0553191, 0.0003608},
		{-0.0316995, -0.0683553, 0.0516555, 0.0208746, -0.0248754, -0.0150011},
	}
	// 4.35..6.0, n=238, rms 7.12%, max 19.93%
	warm = [][]float64{
		{2.514358, -0.7030823, -0.2865629, 0.1360451, 0.0047913, 0.0172631, -0.0001288, -0.0386185, 0.037036},
		{0.8081502, -0.2826201, -0.0119424, 0.102285, 0.0235057, -0.008497, -0.0241109, 0.0190914},
		{-0.0669964, 0.0016981, -0.0033272, -0.0074135, -0.0238128},
	}
	// 5.8..7.3, n=864, rms 1.80%, max 6.81%
	hot = [][]float64{
		{0.9283514, -1.031849, -0.010325, 0.1052938, 0.0253396, -0.0432533, -0.0031894, 0.0075773, -0.0002144, -0.0012898},
		{0.459451, -0.1208277, -0.0079652, 0.0211821, -0.0542587, -0.0052893, 0.0239524, -0.0014965},
		{-0.0542681, 0.1230979, 0.021241, -0.0314084, -0.0082618, 0.0059561},
		{0.1016867, 0.088114, -0.0094023, 0.0065532, -0.0137533},
		{0.0877783, -0.0384321, -0.0187282, 0.0024202, 0.0082124, 0.0011498},
		{-0.079096, 0.0316287},
		{-0.0096345, 0.0070468, 0.0033294},
		{0.0028293, 0.0025129, -0.0037368, 0.0029147},
		{-0.0717539, 0.0321593, -0.00311},
		{0.0032041, -0.0145506, 0.0022402},
	}
)

func expansion(coeff [][]float64, t, r, x, z float64) float64 {
	d, a, b := r+1.5, x-.6, 200*z-3
	v := [...]float64{1, d, d * d, a, b, a * a, b * b, d * b, d * a, a * b}
	var total float64
	for i, c := range coeff {
		// Clenshaw recurrence for the Chebyshev basis
		var f, g float64
		for j := len(c) - 1; j > 0; j-- {
			f, g = 2*t*f-g+c[j], f
		}
		total += v[i] * (t*f - g + c[0])
	}
	return total
}

// Rosseland mean opacity, cm²/g. Smoothly blend regimes over their
// overlap. Below the cool edge use the local H-minus power law.
func opacity(temp, rho, x, z float64) float64 {
	t := math.Log10(temp)
	r := math.Log10(rho) - 3*(t-6)
	var k float64
	if t < 4.55 {
		k = expansion(cool, (max(t, 3.75)-4.15)/.4, r, x, z)
		if t < 3.75 {
			k += 10.5 * (t - 3.75)
		}
	}
	if t > 4.35 && t < 6 {
		k += min(1, (t-4.35)*5) * (expansion(warm, (t-5.175)/.825, r, x, z) - k)
	}
	if t > 5.8 {
		k += min(1, (t-5.8)*5) * (expansion(hot, (min(t, 7.3)-6.55)/.75, r, x, z) - k)
	}
	return math.Exp(k * math.Ln10)
}
