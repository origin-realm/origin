package profile

import (
	"fmt"
	"math"
)

const radians = math.Pi / 180

var monthStarts = [...]int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334, 365}

type SolarPosition struct {
	SinDeclination float64
	DistanceAU     float64
	NormalWPerM2   float64
}

// AtDay computes the idealized orbit at a fractional model day. It has no
// dependency on target temperatures or monthly climate forcing.
func (o Orbit) AtDay(day float64) (SolarPosition, error) {
	if err := o.Validate(); err != nil {
		return SolarPosition{}, err
	}
	if !finite(day) || day < 0 || day >= DaysPerYear {
		return SolarPosition{}, fmt.Errorf("orbital day must be in [0,365)")
	}
	e, peri := o.Eccentricity, o.SolarPerihelionDeg*radians
	b := math.Sqrt(1 - e*e)
	sinNu, cosNu := math.Sincos(-peri)
	equinoxE := math.Atan2(b*sinNu, e+cosNu)
	mean := math.Remainder(equinoxE-e*math.Sin(equinoxE)+2*math.Pi*(day-o.VernalEquinoxDay)/DaysPerYear, 2*math.Pi)
	lower, upper := -math.Pi, math.Pi
	eccentric := mean
	// Bracketed Newton is robust even for a custom high-eccentricity profile.
	for range 64 {
		s, c := math.Sincos(eccentric)
		residual := eccentric - e*s - mean
		if math.Abs(residual) < 1e-14 {
			break
		}
		if residual < 0 {
			lower = eccentric
		} else {
			upper = eccentric
		}
		next := eccentric - residual/(1-e*c)
		if next <= lower || next >= upper {
			next = (lower + upper) / 2
		}
		eccentric = next
	}
	s, c := math.Sincos(eccentric)
	longitude := peri + math.Atan2(b*s, c-e)
	distance := 1 - e*c
	return SolarPosition{
		SinDeclination: math.Sin(o.ObliquityDeg*radians) * math.Sin(longitude),
		DistanceAU:     distance, NormalWPerM2: o.SolarWPerM2AtAU / (distance * distance),
	}, nil
}

type dayForcing struct {
	toaMW             int32
	prefixBefore, end float64
}

// Calendar is immutable after construction. Create a new one when an epoch's
// orbital inputs change; do not cache it solely under the human-readable ID.
type Calendar struct {
	config Config
	rows   int
	days   []dayForcing
}

type Radiation struct {
	TOAMWPerM2        int32
	RequestedMWPerM2  int32
	SurfaceMWPerM2    int32
	UnrealizedMWPerM2 int32
}

func (c *Calendar) Config() Config { return c.config }

// NewLegacyCalendar uses the frozen V1 orbit arithmetic and the same
// sin(latitude) quadrature and monthly allocation as the original profile calendar.
// NewCalendar(LegacyLGM(), rows) is not a substitute: it uses the profile
// orbit solver even when given V1's orbital parameters.
func NewLegacyCalendar(rows int) (*Calendar, error) {
	return newCalendar(LegacyLGM(), rows, func(day float64) (SolarPosition, error) {
		return legacyLGMAtDay(day), nil
	}, false)
}

func NewCalendar(config Config, rows int) (*Calendar, error) {
	return newProfileCalendar(config, rows, false)
}

// NewLatitudeCalendar integrates in latitude, without changing the orbit,
// area weighting, monthly allocation, or the original calendar used by old worlds.
func NewLatitudeCalendar(config Config, rows int) (*Calendar, error) {
	return newProfileCalendar(config, rows, true)
}

func newProfileCalendar(config Config, rows int, latitudeQuadrature bool) (*Calendar, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return newCalendar(config, rows, config.Orbit.AtDay, latitudeQuadrature)
}

func newCalendar(config Config, rows int, atDay func(float64) (SolarPosition, error), latitudeQuadrature bool) (*Calendar, error) {
	if rows < 1 || rows > 1080 {
		return nil, fmt.Errorf("calendar rows must be in 1..1080")
	}
	calendar := &Calendar{config: config, rows: rows, days: make([]dayForcing, rows*DaysPerYear)}
	var position [DaysPerYear]SolarPosition
	for day := range DaysPerYear {
		var err error
		position[day], err = atDay(float64(day) + 0.5)
		if err != nil {
			return nil, err
		}
	}
	for row := range rows {
		lower := -math.Pi/2 + math.Pi*float64(row)/float64(rows)
		upper := -math.Pi/2 + math.Pi*float64(row+1)/float64(rows)
		lo, hi := math.Sin(lower), math.Sin(upper)
		var toa [DaysPerYear]float64
		rowDays := calendar.days[row*DaysPerYear : (row+1)*DaysPerYear]
		for day, p := range position {
			if latitudeQuadrature {
				toa[day] = bandMeanInLatitude(lower, upper, hi-lo, p)
			} else {
				toa[day] = bandMean(lo, hi, p)
			}
			if !finite(toa[day]) || toa[day] < 0 || toa[day] > math.MaxInt32/1000 {
				return nil, fmt.Errorf("orbital radiation exceeds calendar mW representation")
			}
			// Downward rounding also makes the integer surface <= integer TOA.
			rowDays[day].toaMW = int32(toa[day] * 1000)
		}
		for month := range len(monthStarts) - 1 {
			first, end := monthStarts[month], monthStarts[month+1]
			var total, prefix float64
			for _, value := range toa[first:end] {
				total += value
			}
			n := float64(end - first)
			for day := first; day < end; day++ {
				next := prefix + 1 // A whole-month polar-night request is all unrealized.
				if total > 0 {
					next = prefix + toa[day]/total*n
				}
				if day == end-1 {
					next = n
				}
				rowDays[day].prefixBefore, rowDays[day].end = prefix, next
				prefix = next
			}
		}
	}
	return calendar, nil
}

// Keep V1's five unbracketed Newton steps and unwrapped anomaly for replay.
// The selectable profile solver normalizes the angle and uses a bracket.
// Even physically equivalent positions can have different low bits.
func legacyLGMAtDay(day float64) SolarPosition {
	const (
		eccentricity    = lgmEccentricity
		obliquity       = lgmObliquityDeg * radians
		solarPerihelion = lgmSolarPerihelion * radians
	)
	sinNu, cosNu := math.Sincos(-solarPerihelion)
	b := math.Sqrt(1 - eccentricity*eccentricity)
	equinoxE := math.Atan2(b*sinNu, eccentricity+cosNu)
	mean := equinoxE - eccentricity*math.Sin(equinoxE) + 2*math.Pi*(day-VernalEquinoxDay)/DaysPerYear
	eccentric := mean
	for range 5 {
		s, c := math.Sincos(eccentric)
		eccentric -= (eccentric - eccentricity*s - mean) / (1 - eccentricity*c)
	}
	s, c := math.Sincos(eccentric)
	longitude := solarPerihelion + math.Atan2(b*s, c-eccentricity)
	r := 1 - eccentricity*c
	return SolarPosition{
		SinDeclination: math.Sin(obliquity) * math.Sin(longitude),
		DistanceAU:     r,
		NormalWPerM2:   legacySolarWPerM2 / (r * r),
	}
}

// Lookup distributes a monthly mean ground-downward SW request by the actual
// daily TOA shape, not by a second atmospheric transmissivity. Requested daily
// integers sum exactly to source_mW * month_days. Any TOA cap remains visible.
func (c *Calendar) Lookup(row, day int, monthlyRSDSMW int32) (Radiation, error) {
	if c == nil || row < 0 || row >= c.rows || day < 0 || day >= DaysPerYear || monthlyRSDSMW < 0 || monthlyRSDSMW > 1_500_000 {
		return Radiation{}, fmt.Errorf("invalid calendar lookup")
	}
	d := c.days[row*DaysPerYear+day]
	requested := int32(math.Round(float64(monthlyRSDSMW)*d.end) - math.Round(float64(monthlyRSDSMW)*d.prefixBefore))
	surface := min(requested, d.toaMW)
	return Radiation{
		TOAMWPerM2: d.toaMW, RequestedMWPerM2: requested,
		SurfaceMWPerM2: surface, UnrealizedMWPerM2: requested - surface,
	}, nil
}

// Berger (1978), daily-mean geometry with area weighting in sin(latitude).
// Polar-day boundaries split the quadrature before smooth-panel integration.
func bandMean(lower, upper float64, p SolarPosition) float64 {
	sinDec := p.SinDeclination
	cosDec := math.Sqrt(max(0, 1-sinDec*sinDec))
	integral := integrateBand(lower, upper, cosDec, func(sinLat float64) float64 {
		return projection(sinLat, sinDec, cosDec)
	})
	return p.NormalWPerM2 * integral / (upper - lower)
}

func bandMeanInLatitude(lower, upper, deltaSin float64, p SolarPosition) float64 {
	sinDec := p.SinDeclination
	cosDec := math.Sqrt(max(0, 1-sinDec*sinDec))
	polarCircle := math.Atan2(cosDec, math.Abs(sinDec))
	// d(sin φ) = cos φ dφ. The area normalization is unchanged.
	integral := integrateBand(lower, upper, polarCircle, func(latitude float64) float64 {
		sinLat, cosLat := math.Sincos(latitude)
		return projection(sinLat, sinDec, cosDec) * cosLat
	})
	return p.NormalWPerM2 * integral / deltaSin
}

func integrateBand(lower, upper, polarCircle float64, at func(float64) float64) float64 {
	points := [...]float64{lower, min(upper, max(lower, -polarCircle)), min(upper, max(lower, polarCircle)), upper}
	var integral float64
	for i := range len(points) - 1 {
		a, b := points[i], points[i+1]
		if a == b {
			continue
		}
		middle, half := (a+b)/2, (b-a)/2
		for _, g := range [...]struct{ x, w float64 }{
			{0.1834346424956498, 0.3626837833783620},
			{0.5255324099163290, 0.3137066458778873},
			{0.7966664774136267, 0.2223810344533745},
			{0.9602898564975363, 0.1012285362903763},
		} {
			integral += g.w * half * (at(middle-half*g.x) + at(middle+half*g.x))
		}
	}
	return integral
}

func projection(sinLat, sinDec, cosDec float64) float64 {
	offset := sinLat * sinDec
	amplitude := math.Sqrt(max(0, 1-sinLat*sinLat)) * cosDec
	if offset <= -amplitude {
		return 0
	}
	if offset >= amplitude {
		return offset
	}
	hour := math.Acos(-offset / amplitude)
	return (hour*offset + amplitude*math.Sin(hour)) / math.Pi
}
