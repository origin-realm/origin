package eclipse

import (
	"math"
	"time"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

type Site struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Lat       float64 `json:"lat_deg"`
	Lon       float64 `json:"lon_deg"`
	Elevation float64 `json:"elevation_m"`
}

type siteResult struct {
	Site
	Visibility   string            `json:"visibility"`
	VisibleStart string            `json:"visible_start_utc,omitempty"`
	VisibleEnd   string            `json:"visible_end_utc,omitempty"`
	Contacts     map[string]string `json:"contacts"`
}

type pathPoint struct {
	UTC       string  `json:"utc"`
	UT1       string  `json:"ut1"`
	Lat       float64 `json:"lat_deg"`
	Lon       float64 `json:"lon_deg"`
	Magnitude float64 `json:"magnitude"`
}

type circumstances struct {
	Date           string       `json:"date"`
	Kind           string       `json:"kind"`
	GreatestUTC    string       `json:"greatest_utc"`
	GreatestUT1    string       `json:"greatest_ut1"`
	Greatest       pathPoint    `json:"greatest_center"`
	Magnitude      float64      `json:"magnitude"`
	MaxMagnitude   float64      `json:"max_centerline_magnitude"`
	CenterDuration float64      `json:"center_duration_s"`
	CentralPath    []pathPoint  `json:"centerline,omitempty"`
	Sites          []siteResult `json:"sites,omitempty"`
}

type eclipseDay struct {
	day      int
	rot      rotation
	tr       trajectory
	greatest float64
	first    float64
	last     float64
}

// Each search is seeded only by the model state. The generous half-radian
// geocentric filter admits adjacent days too, well beyond one day's motion.
func findDay(day int, midnight orbit.State, rot rotation) (*eclipseDay, error) {
	s := midnight.Positions
	if angle(sub(s[sun], s[earth]), sub(s[moon], s[earth])) > 0.5 {
		return nil, nil
	}
	tr, err := newTrajectory(midnight)
	if err != nil {
		return nil, err
	}
	d := &eclipseDay{day: day, rot: rot, tr: tr}
	lo := rot.ttUTC() / secondsPerDay
	const quarter = 0.25
	for left := lo - quarter; left < lo+1; left += quarter {
		mid, right := left+quarter, left+2*quarter
		if d.distance2(mid) >= d.distance2(left) || d.distance2(mid) > d.distance2(right) {
			continue
		}
		greatest := minimum(d.distance2, left, right)
		if greatest < lo || greatest >= lo+1 || d.axisAt(greatest).clearance() <= 0 {
			continue
		}
		d.greatest = greatest
		clearance := func(t float64) float64 { return d.axisAt(t).clearance() }
		d.first = zero(clearance, greatest-4*hour, greatest)
		d.last = zero(clearance, greatest, greatest+4*hour)
		return d, nil
	}
	return nil, nil
}

type axisLine struct {
	offset vector // nearest point on the axis to geocenter, WGS84 fixed km
	dir    vector // unit vector away from the Sun, WGS84 fixed
	sun    vector // topocentric vectors below are in AU
	moon   vector
}

func (d *eclipseDay) axisAt(t float64) axisLine {
	tr := &d.tr
	s, m := tr.rays(t, tr.pos(earth, t))
	f := earthFrame(d.day, t, d.rot)
	dir := unit(sub(m, s))
	offset := sub(m, scale(dir, dot(m, dir)))
	return axisLine{f.toFixed(scale(offset, auKM)), f.toFixed(dir), f.toFixed(s), f.toFixed(m)}
}

func (d *eclipseDay) distance2(t float64) float64 {
	tr := &d.tr
	s, m := tr.rays(t, tr.pos(earth, t))
	if dot(s, m) <= 0 {
		return math.Inf(1) // Moon on the wrong side of Earth.
	}
	miss := cross(m, unit(sub(m, s)))
	return dot(miss, miss)
}

func ellipsoid(v vector) vector { return vector{v[0] / earthA, v[1] / earthA, v[2] / earthB} }

func (a axisLine) quad() (p, halfQ, discriminant float64) {
	offset, dir := ellipsoid(a.offset), ellipsoid(a.dir)
	p = dot(dir, dir)
	halfQ = dot(offset, dir)
	return p, halfQ, halfQ*halfQ - p*(dot(offset, offset)-1)
}

func (a axisLine) clearance() float64 {
	_, _, discriminant := a.quad()
	return discriminant
}

func (a axisLine) ground() (lat, lon, ratio float64, visible bool) {
	p, halfQ, discriminant := a.quad()
	if discriminant < 0 {
		return 0, 0, 0, false
	}
	t := (-halfQ - math.Sqrt(discriminant)) / p // Sun-facing intersection.
	fixed := add(a.offset, scale(a.dir, t))
	lat = math.Atan2(fixed[2]/(earthB*earthB), math.Hypot(fixed[0], fixed[1])/(earthA*earthA)) / deg
	lon = math.Atan2(fixed[1], fixed[0]) / deg
	view := scale(fixed, 1/auKM)
	return lat, lon, diameterRatio(sub(a.sun, view), sub(a.moon, view)), true
}

func diameterRatio(s, m vector) float64 {
	return math.Asin(moonRadius/length(m)) / math.Asin(sunRadius/length(s))
}

func (d *eclipseDay) point(t float64) (pathPoint, bool) {
	lat, lon, ratio, ok := d.axisAt(t).ground()
	return pathPoint{timestamp(d.day, d.rot.utc(t)), timestamp(d.day, d.rot.ut1(t)), lat, lon, ratio}, ok
}

func (d *eclipseDay) summarize(sites []Site, path bool) circumstances {
	ge, _ := d.point(d.greatest)
	result := circumstances{
		Date: dayDate(d.day).Format(time.DateOnly), Kind: "A", GreatestUTC: ge.UTC, GreatestUT1: ge.UT1,
		Greatest: ge, Magnitude: ge.Magnitude, MaxMagnitude: ge.Magnitude,
	}
	if ge.Magnitude >= 1 {
		result.Kind = "T"
	}
	lo, hi := d.first+1e-8, d.last-1e-8 // just inside the central tangent limits
	const samples = 120
	minRatio, maxRatio, peak := ge.Magnitude, ge.Magnitude, d.greatest
	for i := range samples + 1 {
		t := lo + (hi-lo)*float64(i)/samples
		point, ok := d.point(t)
		if !ok {
			continue
		}
		minRatio = math.Min(minRatio, point.Magnitude)
		if point.Magnitude > maxRatio {
			maxRatio, peak = point.Magnitude, t
		}
		if path {
			result.CentralPath = append(result.CentralPath, point)
		}
	}
	width := (hi - lo) / samples
	peak = minimum(func(t float64) float64 {
		_, _, ratio, _ := d.axisAt(t).ground()
		return -ratio
	}, math.Max(lo, peak-width), math.Min(hi, peak+width))
	_, _, peakRatio, _ := d.axisAt(peak).ground()
	result.MaxMagnitude = math.Max(maxRatio, peakRatio)
	if minRatio < 1 && result.MaxMagnitude > 1 {
		result.Kind = "H"
	}
	center := Site{Lat: ge.Lat, Lon: ge.Lon}
	local := d.local(center)
	c2, c2ok := local.contacts["c2"]
	c3, c3ok := local.contacts["c3"]
	if c2ok && c3ok {
		result.CenterDuration = (c3 - c2) * secondsPerDay
	}
	for _, site := range sites {
		local := d.local(site)
		times := make(map[string]string)
		for key, t := range local.contacts {
			times[key] = timestamp(d.day, d.rot.utc(t))
		}
		at := siteResult{Site: site, Visibility: local.visibility, Contacts: times}
		if local.end > local.start {
			at.VisibleStart = timestamp(d.day, d.rot.utc(local.start))
			at.VisibleEnd = timestamp(d.day, d.rot.utc(local.end))
		}
		result.Sites = append(result.Sites, at)
	}
	return result
}

func fixedSite(s Site) (location, up vector) {
	slat, clat := math.Sincos(s.Lat * deg)
	slon, clon := math.Sincos(s.Lon * deg)
	n := earthA * earthA / math.Hypot(earthA*clat, earthB*slat)
	h := s.Elevation / 1000
	return scale(vector{(n + h) * clat * clon, (n + h) * clat * slon,
			(n*earthB*earthB/(earthA*earthA) + h) * slat}, 1/auKM),
		vector{clat * clon, clat * slon, slat}
}

type localResult struct {
	contacts   map[string]float64
	visibility string
	start, end float64
}

func (d *eclipseDay) local(site Site) localResult {
	place, up := fixedSite(site)
	angles := func(t float64) (separation, solar, lunar, sinAltitude float64) {
		f := earthFrame(d.day, t, d.rot)
		tr := &d.tr
		observer := add(tr.pos(earth, t), f.toInertial(place))
		s, m := tr.rays(t, observer)
		return angle(s, m), math.Asin(sunRadius / length(s)), math.Asin(moonRadius / length(m)),
			dot(unit(s), f.toInertial(up))
	}
	lo, hi := d.greatest-4*hour, d.greatest+4*hour
	outer := func(t float64) float64 {
		a, s, m, _ := angles(t)
		return a - s - m
	}
	inner := func(t float64) float64 {
		a, s, m, _ := angles(t)
		return a - math.Abs(s-m)
	}
	peak := minimum(func(t float64) float64 {
		a, s, m, _ := angles(t)
		return (a + s - m) / (2 * s) // greatest covered fraction of solar diameter
	}, lo, hi)
	times := make(map[string]float64)
	if outer(peak) >= 0 {
		return localResult{contacts: times, visibility: "none"}
	}
	c1, c4 := zero(outer, lo, peak), zero(outer, peak, hi)
	candidates := map[string]float64{"c1": c1, "maximum": peak, "c4": c4}
	visibility := "partial"
	if inner(peak) < 0 {
		c2, c3 := zero(inner, c1, peak), zero(inner, peak, c4)
		_, s, m, _ := angles(peak)
		candidates["c2"], candidates["c3"] = c2, c3
		visibility = "annular"
		if m > s {
			visibility = "total"
		}
	}
	horizon := func(t float64) float64 {
		_, s, _, altitude := angles(t)
		return altitude + math.Sin(s) // upper limb, geometric horizon
	}
	for key, t := range candidates {
		if horizon(t) > 0 {
			times[key] = t
		}
	}
	start, end := c1, c4
	if horizon(c1) <= 0 || horizon(c4) <= 0 {
		// Find an interior visible instant even when the geometric maximum
		// is already below the horizon. Then solve the horizon boundaries.
		best := minimum(func(t float64) float64 { return -horizon(t) }, c1, c4)
		if horizon(best) <= 0 {
			return localResult{contacts: times, visibility: "below_horizon"}
		}
		if horizon(c1) <= 0 {
			start = zero(horizon, c1, best)
		}
		if horizon(c4) <= 0 {
			end = zero(horizon, best, c4)
		}
	}
	if len(times) != len(candidates) {
		visibility += "_horizon_limited"
	}
	return localResult{times, visibility, start, end}
}

func minimum(f func(float64) float64, lo, hi float64) float64 {
	const phi = 0.6180339887498949
	left, right := hi-phi*(hi-lo), lo+phi*(hi-lo)
	fl, fr := f(left), f(right)
	for range 44 {
		if fl <= fr {
			hi, right, fr = right, left, fl
			left = hi - phi*(hi-lo)
			fl = f(left)
		} else {
			lo, left, fl = left, right, fr
			right = lo + phi*(hi-lo)
			fr = f(right)
		}
	}
	return (lo + hi) / 2
}

func zero(f func(float64) float64, lo, hi float64) float64 {
	sign := math.Signbit(f(lo))
	for range 44 {
		mid := (lo + hi) / 2
		if math.Signbit(f(mid)) == sign {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}
