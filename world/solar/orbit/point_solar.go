package orbit

import (
	"errors"
	"math"
)

const (
	maxPointEccentricity = 0.10
	modelDaySeconds      = 86_400
	modelYearSeconds     = 365 * modelDaySeconds
	modelEquinoxSecond   = 79.5 * modelDaySeconds
	modelOrbitRate       = 2 * math.Pi / modelYearSeconds
	modelSpinRate        = 2*math.Pi/modelDaySeconds + modelOrbitRate
)

// PointSun is a fixed-element, idealized point on a rotating Earth. Its 365-day
// mean-solar clock starts at model January 1 midnight at longitude zero; the
// vernal equinox is March 21 at noon. It is not UTC or a measured ephemeris.
// The point model supports eccentricity in [0, 0.10]. At this limit
// Kepler's equation has slope at least 0.90 even at perihelion, so the
// existing anomaly solver is well-conditioned throughout the modeled orbit.
type PointSun struct {
	eccentricity, orbitRatio, solarPerihelion, meanAtEquinox float64
	sinTilt, cosTilt, sinLat, cosLat, eastLongitude          float64
	irradianceAtSemimajorAxis, curvatureBound                float64
}

// NewPointSun uses the same orbital-element convention as Daily: perihelion
// is heliocentric, so the apparent Sun is on the opposite side. Irradiance
// is specified at 1 AU, latitude is north-positive and longitude east-positive
// in [-180, 180). The Result's epoch fields do not set the model clock.
func NewPointSun(elements Result, irradianceAtOneAU, latitudeDeg, longitudeDeg float64) (*PointSun, error) {
	e := elements.Eccentricity
	tilt := elements.ObliquityDeg
	perihelion := elements.PerihelionDeg
	if !(0 <= e && e <= maxPointEccentricity) {
		return nil, errors.New("point sun: eccentricity must be in [0, 0.10]")
	}
	if !(0 <= tilt && tilt <= 90) ||
		!(0 <= perihelion && perihelion < 360) || !(elements.SemiMajorAxisAU > 0) ||
		!(irradianceAtOneAU > 0) || !(math.Abs(latitudeDeg) <= 90) ||
		!(-180 <= longitudeDeg && longitudeDeg < 180) {
		return nil, errors.New("point sun: invalid orbital elements, irradiance or site")
	}
	atSemimajor := irradianceAtOneAU / elements.SemiMajorAxisAU / elements.SemiMajorAxisAU
	bound := pointFluxCurvature(e, atSemimajor)
	minimumDistance := 1 - e
	if !(bound > 0) || math.IsInf(bound, 0) || math.IsInf(atSemimajor/(minimumDistance*minimumDistance), 0) {
		return nil, errors.New("point sun: irradiance scale outside numerical range")
	}

	apparentPerihelion := (perihelion + 180) * degrees
	orbitRatio := math.Sqrt(1 - e*e)
	sinNu, cosNu := math.Sincos(-apparentPerihelion)
	equinoxE := math.Atan2(orbitRatio*sinNu, e+cosNu)
	sinTilt, cosTilt := math.Sincos(tilt * degrees)
	sinLat, cosLat := math.Sincos(latitudeDeg * degrees)
	if math.Abs(latitudeDeg) == 90 {
		cosLat = 0
	}
	return &PointSun{
		eccentricity: e, orbitRatio: orbitRatio, solarPerihelion: apparentPerihelion,
		meanAtEquinox: equinoxE - e*math.Sin(equinoxE),
		sinTilt:       sinTilt, cosTilt: cosTilt, sinLat: sinLat, cosLat: cosLat,
		eastLongitude:             longitudeDeg * degrees,
		irradianceAtSemimajorAxis: atSemimajor, curvatureBound: bound,
	}, nil
}

// SignedFlux returns the top-of-atmosphere horizontal irradiance (W/m²) before
// horizon clipping. A negative value means below the geometric horizon.
// Model time wraps every 365 days, including at negative finite times.
// Non-finite time returns NaN.
func (p *PointSun) SignedFlux(modelSecond float64) float64 {
	second := math.Mod(modelSecond, modelYearSeconds)
	if math.IsNaN(second) {
		return second
	}
	if second < 0 {
		second += modelYearSeconds
	}
	mean := p.meanAtEquinox + modelOrbitRate*(second-modelEquinoxSecond)
	eccentric := eccentricAnomaly(math.Remainder(mean, 2*math.Pi), p.eccentricity)
	sinE, cosE := math.Sincos(eccentric)
	longitude := p.solarPerihelion + math.Atan2(p.orbitRatio*sinE, cosE-p.eccentricity)
	sinLon, cosLon := math.Sincos(longitude)
	distance := 1 - p.eccentricity*cosE

	// Dot the solar direction in equatorial coordinates with the site's zenith.
	// Rotating the vector avoids a singular right ascension at a celestial pole.
	meridian := 2*math.Pi*(math.Mod(second, modelDaySeconds)/modelDaySeconds-0.5) +
		p.eastLongitude + mean + p.solarPerihelion
	sinMeridian, cosMeridian := math.Sincos(meridian)
	projection := p.cosLat*(cosMeridian*cosLon+sinMeridian*p.cosTilt*sinLon) +
		p.sinLat*p.sinTilt*sinLon
	return p.irradianceAtSemimajorAxis / (distance * distance) * projection
}

// CurvatureBound bounds the idealized signed flux's second time derivative
// (W/m²/s²), before floating-point error, everywhere in the model year.
func (p *PointSun) CurvatureBound() float64 { return p.curvatureBound }

func pointFluxCurvature(e, atSemimajor float64) float64 {
	// rho = r/a = 1 - e*cos(E), E' = n/rho; q is the minimum rho.
	q := 1 - e
	eccentricSpeed := modelOrbitRate / q
	distanceSpeed := e * eccentricSpeed
	distanceAcceleration := e*eccentricSpeed*eccentricSpeed + e*eccentricSpeed*distanceSpeed/q
	inverseSquare := 1 / (q * q)
	inverseSquareSpeed := 2 * distanceSpeed / (q * q * q)
	inverseSquareAcceleration := inverseSquare *
		(6*distanceSpeed*distanceSpeed/(q*q) + 2*distanceAcceleration/q)

	// True longitude advances at n*sqrt(1-e²)/rho². At fixed latitude
	// the zenith rotates at the mean spin rate. Bound their dot product
	// and its two derivatives using unit-vector norms.
	rateScale := modelOrbitRate * math.Sqrt(1-e*e)
	projectionSpeed := modelSpinRate + rateScale*inverseSquare
	projectionAcceleration := projectionSpeed*projectionSpeed + rateScale*inverseSquareSpeed
	return atSemimajor * (inverseSquareAcceleration +
		2*inverseSquareSpeed*projectionSpeed + inverseSquare*projectionAcceleration)
}
