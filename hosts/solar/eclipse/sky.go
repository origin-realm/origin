package eclipse

import (
	"math"
	"time"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

const (
	secondsPerDay = 86400
	auKM          = 149597870.7
	lightAUPerDay = 299792.458 * secondsPerDay / auKM
	earthA        = 6378.137
	earthB        = earthA * (1 - 1/298.257223563)
	sunRadius     = 695700 / auKM
	moonRadius    = 1737.4 / auKM
	deg           = math.Pi / 180
	hour          = 1.0 / 24
	// Fixed before comparing with historical eclipses. This also spaces the
	// Hermite knots used for substep geometry; it is not a fit parameter.
	substepsPerDay = 24
)

const sun, earth, moon = 0, 3, 9 // Body indices of orbit.State.

var epoch = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

type vector = orbit.Vec

func add(a, b vector) vector           { return vector{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func sub(a, b vector) vector           { return vector{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func scale(a vector, k float64) vector { return vector{a[0] * k, a[1] * k, a[2] * k} }
func dot(a, b vector) float64          { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func cross(a, b vector) vector {
	return vector{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
func length(a vector) float64   { return math.Sqrt(dot(a, a)) }
func unit(a vector) vector      { return scale(a, 1/length(a)) }
func angle(a, b vector) float64 { return math.Atan2(length(cross(a, b)), dot(a, b)) }
func rotateX(a vector, r float64) vector {
	s, c := math.Sincos(r)
	return vector{a[0], c*a[1] - s*a[2], s*a[1] + c*a[2]}
}
func rotateY(a vector, r float64) vector {
	s, c := math.Sincos(r)
	return vector{c*a[0] + s*a[2], a[1], -s*a[0] + c*a[2]}
}
func rotateZ(a vector, r float64) vector {
	s, c := math.Sincos(r)
	return vector{c*a[0] - s*a[1], s*a[0] + c*a[1], a[2]}
}

func stepDay(s orbit.State, direction int) (orbit.State, error) {
	return orbit.IntegrateDay(s, float64(direction), substepsPerDay)
}

// A UTC day is represented by an integer offset from epoch. Dynamical seconds
// are TDB treated as TT (at most 2 ms here); UTC/UT1 conversion is explicit.
func dayIndex(date time.Time) int { return int(date.Sub(epoch).Hours() / 24) }
func dayDate(day int) time.Time   { return epoch.AddDate(0, 0, day) }

type rotation struct {
	TAIMinusUTC int     `json:"tai_minus_utc_s"`
	DUT1        float64 `json:"ut1_minus_utc_s"`
	DUT1Next    float64 `json:"next_ut1_minus_utc_s"`
	Sigma       float64 `json:"dut1_sigma_s"`
	Source      string  `json:"source"`
}

func (r rotation) ttUTC() float64 { return float64(r.TAIMinusUTC) + 32.184 }
func (r rotation) dut1(t float64) float64 {
	return r.DUT1 + (t-r.ttUTC()/secondsPerDay)*(r.DUT1Next-r.DUT1)
}
func (r rotation) utc(t float64) float64 { return t - r.ttUTC()/secondsPerDay }
func (r rotation) ut1(t float64) float64 { return r.utc(t) + r.dut1(t)/secondsPerDay }
func (r rotation) fromUT1(u float64) float64 {
	// Inverse of the linear interpolation of UT1−UTC in fractional UTC days.
	return r.ttUTC()/secondsPerDay + (u-r.DUT1/secondsPerDay)/(1+(r.DUT1Next-r.DUT1)/secondsPerDay)
}

func timestamp(day int, dayFraction float64) string {
	ns := math.Round(dayFraction*secondsPerDay*1e3) * 1e6
	return dayDate(day).Add(time.Duration(ns)).Format("2006-01-02T15:04:05.000Z")
}

type frame struct{ zeta, theta, z, sidereal float64 }

// IAU 1976 precession and GMST (mean sidereal time). Small polar motion
// and nutation terms are intentionally omitted, not fitted to any path.
func earthFrame(day int, t float64, rot rotation) frame {
	ttDays := orbit.InitialJulianDateTDB - 2451545.0 + float64(day) + t
	utDays := orbit.InitialJulianDateTDB - 2451545.0 + float64(day) + rot.ut1(t)
	T := ttDays / 36525
	arcsec := deg / 3600
	g := 280.46061837 + 360.98564736629*utDays + T*T*(0.000387933-T/38710000)
	return frame{
		zeta:     T * (2306.2181 + T*(0.30188+0.017998*T)) * arcsec,
		theta:    T * (2004.3109 - T*(0.42665+0.041833*T)) * arcsec,
		z:        T * (2306.2181 + T*(1.09468+0.018203*T)) * arcsec,
		sidereal: math.Remainder(g, 360) * deg,
	}
}

const obliquity = 84381.448 / 3600 * deg

func (f frame) toFixed(v vector) vector {
	eq := rotateX(v, obliquity)
	return rotateZ(rotateY(rotateZ(eq, f.zeta), -f.theta), f.z-f.sidereal)
}
func (f frame) toInertial(v vector) vector {
	eq := rotateZ(rotateY(rotateZ(v, f.sidereal-f.z), f.theta), -f.zeta)
	return rotateX(eq, -obliquity)
}

// Fractional times are local to the trajectory's day, to avoid subtracting
// large Julian dates during root finding. Knots span local days −0.5 to +1.5.
type trajectory [2*substepsPerDay + 1]orbit.State

func newTrajectory(midnight orbit.State) (trajectory, error) {
	var tr trajectory
	const middle = substepsPerDay / 2
	tr[middle] = midnight
	for _, direction := range []int{-1, 1} {
		for i := middle + direction; i >= 0 && i < len(tr); i += direction {
			state, err := orbit.IntegrateDay(tr[i-direction], float64(direction)*hour, 1)
			if err != nil {
				return trajectory{}, err
			}
			tr[i] = state
		}
	}
	return tr, nil
}

func (tr *trajectory) pos(body int, t float64) vector {
	offset := (t + 0.5) * substepsPerDay
	i := int(math.Floor(offset))
	u := offset - float64(i)
	left, right := tr[i], tr[i+1]
	a, b := left.Positions[body], right.Positions[body]
	v, w := left.Velocities[body], right.Velocities[body]
	return add(a, add(scale(sub(b, a), u*u*(3-2*u)),
		scale(add(scale(v, (1-u)*(1-u)), scale(w, u*(u-1))), u*hour)))
}

func (tr *trajectory) retarded(body int, t float64, observer vector) vector {
	rel := sub(tr.pos(body, t), observer)
	for range 3 {
		rel = sub(tr.pos(body, t-length(rel)/lightAUPerDay), observer)
	}
	return rel
}

// Source vectors use the same receiving observer and each body's own
// light-time. The eclipse contact angle is the angle between incoming rays;
// no Earth-velocity shift is applied to one ray but not the other.
func (tr *trajectory) rays(t float64, observer vector) (vector, vector) {
	return tr.retarded(sun, t, observer), tr.retarded(moon, t, observer)
}
