package orbit

import "math"

// NominalLuminosityW is the IAU 2015 B3 nominal solar luminosity in watts.
const NominalLuminosityW = 3.828e26

// Daily gives the mean top-of-atmosphere flux (W/m²) at a point latitude,
// including nighttime. Day is continuous in the periodic 365-day calendar:
// Jan 1 midnight = 0, equinox = 79.5. Use n+0.5 for the midpoint of day n.
// Declination and distance are held at the specified instant over one rotation.
func Daily(r Result, luminosityW, latitudeDeg, day float64) float64 {
	if !(r.Eccentricity >= 0 && r.Eccentricity < 1) || !(r.SemiMajorAxisAU > 0) ||
		!(luminosityW >= 0) || math.IsInf(luminosityW, 0) || !(math.Abs(latitudeDeg) <= 90) {
		return math.NaN()
	}

	// The planet's heliocentric perihelion and the Sun's apparent longitude at
	// perihelion differ by 180°. In this apparent-Sun frame the equinox is λ=0.
	perihelion := (r.PerihelionDeg + 180) * degrees
	e := r.Eccentricity
	b := math.Sqrt(1 - e*e)
	sinNu, cosNu := math.Sincos(-perihelion)
	atEquinox := math.Atan2(b*sinNu, e+cosNu)
	mean := atEquinox - e*math.Sin(atEquinox) + 2*math.Pi*math.Mod(day-79.5, 365)/365
	eccentric := eccentricAnomaly(math.Remainder(mean, 2*math.Pi), e)
	sinE, cosE := math.Sincos(eccentric)
	longitude := perihelion + math.Atan2(b*sinE, cosE-e)
	distanceM := metersPerAU * r.SemiMajorAxisAU * (1 - e*cosE)
	normalFlux := luminosityW / (4 * math.Pi * distanceM * distanceM)

	sinDec := math.Sin(r.ObliquityDeg*degrees) * math.Sin(longitude)
	sinLat, cosLat := math.Sincos(latitudeDeg * degrees)
	offset := sinLat * sinDec
	amplitude := cosLat * math.Sqrt(1-sinDec*sinDec)
	if offset <= -amplitude {
		return 0 // Polar night, including a ray tangent to the horizon.
	}
	if offset >= amplitude {
		return normalFlux * offset // Polar day.
	}
	sunset := math.Acos(-offset / amplitude)
	return normalFlux * (sunset*offset + amplitude*math.Sin(sunset)) / math.Pi
}

// Newton with a monotone bracket also handles eccentricities far above Earth's.
func eccentricAnomaly(mean, e float64) float64 {
	low, high := -math.Pi, math.Pi
	x := mean
	for range 56 {
		s, c := math.Sincos(x)
		residual := x - e*s - mean
		if math.Abs(residual) <= 1e-15 {
			break
		}
		if residual < 0 {
			low = x
		} else {
			high = x
		}
		next := x - residual/(1-e*c)
		if next <= low || next >= high {
			next = (low + high) / 2
		}
		x = next
	}
	return x
}
