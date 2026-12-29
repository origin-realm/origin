// Package gridscale builds and reads a finite-volume spherical grid.
// Geographic angles are in degrees, lengths in metres, area in m².
// Archived patches retain their original versioned wire identifiers.
package gridscale

import (
	"fmt"
	"math"
)

const (
	Version             = "kedu/grid/2"
	LegacyVersion       = "kedu/grid/1"
	Width               = 21600
	Height              = 10800
	Radius              = 6371008.4
	legacyRadius        = 6371000.
	Arc                 = math.Pi / Height
	Minute              = Radius * Arc
	legacyMinute        = legacyRadius * Arc
	Divisions           = 185328
	ticks         int64 = Divisions * 65536
)

var subdivisions = [...]int{4, 3, 3, 4, 13, 3, 3, 11}
var parentSpans = [...]int{300, 60, 10, 1}

type geometry struct {
	version        string
	radius, minute float64
}

var defaultGeometry = geometry{Version, Radius, Minute}

func geometryFor(version string) (geometry, error) {
	switch version {
	case Version:
		return defaultGeometry, nil
	case LegacyVersion:
		return geometry{LegacyVersion, legacyRadius, legacyMinute}, nil
	default:
		return geometry{}, fmt.Errorf("gridscale: unknown patch version %q (want %s or %s)", version, LegacyVersion, Version)
	}
}

type Address struct {
	Row, Col int   // DEM, starting at NW
	X, Y     int64 // ticks within this minute; east and south are positive
}

// Fold the supported longitude range before doing arithmetic on the angle.
// Leave out-of-range camera origins to the camera's existing behavior.
func canonicalLon(lon float64) float64 {
	switch {
	case lon >= -540 && lon < -180:
		return lon + 360
	case lon >= 180 && lon < 540:
		return lon - 360
	case lon == 540:
		return -180
	default:
		return lon
	}
}

// Locate uses the engine's south-inclusive latitude convention. The antimeridian
// has one address, and longitude at a pole carries no information.
func Locate(lat, lon float64) (Address, error) {
	if !(lat >= -90 && lat <= 90 && lon >= -540 && lon <= 540) {
		return Address{}, fmt.Errorf("gridscale: latitude must be -90..90 and longitude -540..540")
	}
	x := int64(math.Round((canonicalLon(lon) + 180) * (60 * float64(ticks))))
	y := int64(math.Round((90 - lat) * (60 * float64(ticks))))
	x = (x + Width*ticks) % (Width * ticks)
	if y == 0 || y == Height*ticks {
		x = Width * ticks / 2
	}
	r := max(0, (y-1)/ticks)
	return Address{int(r), int(x / ticks), x % ticks, y - r*ticks}, nil
}

func wrap(c int) int           { return (c%Width + Width) % Width }
func slot(r, c int) int        { return (35-r/300)*72 + (c/300+36)%72 }
func band(mid float64) float64 { return math.Sin(Arc * min(mid, Height-mid)) }

// Area in the spherical strip [r,r+span], width span minutes. Unlike a
// difference of sines this stays accurate at centimetre scales at either pole.
func CellArea(r, span float64) float64 {
	return defaultGeometry.cellArea(r, span)
}

// CellAreaVersion computes the area under an explicitly selected patch version.
func CellAreaVersion(version string, r, span float64) (float64, error) {
	g, err := geometryFor(version)
	if err != nil {
		return 0, err
	}
	return g.cellArea(r, span), nil
}

func (g geometry) cellArea(r, span float64) float64 {
	return 2 * g.radius * g.radius * (span * Arc) * math.Sin(.5*span*Arc) * band(r+.5*span)
}

// local v is the fraction of spherical area north of the sample, not latitude.
func areaY(r int, t float64) float64 {
	if t == 0 || t == 1 {
		return t
	}
	// Reflect before adding the fractional row; avoid subtracting ~10800 twice.
	base, sign := float64(r), 1.
	if r >= Height/2 {
		base, sign = float64(Height-r), -1
	}
	return math.Sin(.5*Arc*t) * math.Sin(Arc*(base+sign*.5*t)) / (math.Sin(.5*Arc) * math.Sin(Arc*(base+sign*.5)))
}

type Values struct {
	H float64 // terrain, including land-ice surface or seabed
	S float64 // kg of snow water equivalent per m² of whole footprint
	P float64 // kg live plant carbon per m² of whole footprint
}

func (v Values) plus(a Values) Values   { return Values{v.H + a.H, v.S + a.S, v.P + a.P} }
func (v Values) times(k float64) Values { return Values{k * v.H, k * v.S, k * v.P} }

type Level struct {
	Row, Col                   int64
	NorthSouth, EastWest, Area float64
	Mean                       Values
	Source                     string
}

func (g geometry) level(r, c int64, span float64, v Values, src string) Level {
	a := span * g.minute
	// Reflect the *integer* index before any products near the south pole.
	rows := int64(math.Round(Height / span))
	mid := (float64(min(r, rows-1-r)) + .5) * span
	w := a * math.Sin(Arc*mid)
	return Level{r, c, a, w, 2 * g.radius * math.Sin(.5*span*Arc) * w, v, src}
}

func (g geometry) checkParents(p *Patch) error {
	// Relative tolerance covers floating-point differences across readers,
	// even on the narrow polar rows, but is far below the radius change.
	close := func(got, want float64) bool { return math.Abs(got-want) <= 2e-12*want }
	for i, span := range parentSpans {
		want := g.level(int64(p.Row/span), int64(p.Col/span), float64(span), Values{}, "")
		got := p.Parents[i]
		if got.Row != want.Row || got.Col != want.Col || !close(got.NorthSouth, want.NorthSouth) ||
			!close(got.EastWest, want.EastWest) || !close(got.Area, want.Area) {
			return fmt.Errorf("gridscale: parent level %d geometry does not match %s", i, g.version)
		}
	}
	return nil
}

// Result carries the same immutable source identity as the queried Patch.
// Ground is a point value; Levels includes the full ancestor path.
type Result struct {
	Version          string
	Source           SnapshotRef
	Lat, Lon, ScaleM float64
	Selected         int
	Levels           []Level
	Ground           Values
}

func (p *Patch) Query(lat, lon, scale float64) (Result, error) {
	g, err := geometryFor(p.Version)
	if err != nil {
		return Result{}, err
	}
	if !(scale >= .01 && scale <= 600000) {
		return Result{}, fmt.Errorf("gridscale: query scale must be 0.01..600000 metres")
	}
	source := p.Source.copy()
	if err := source.validate(); err != nil {
		return Result{}, err
	}
	a, err := Locate(lat, lon)
	if err != nil {
		return Result{}, err
	}
	if a.Row != p.Row || a.Col != p.Col {
		return Result{}, fmt.Errorf("gridscale: coordinates are outside this minute patch")
	}
	if err := g.checkParents(p); err != nil {
		return Result{}, err
	}
	result := Result{Version: p.Version, Source: source, Lat: lat, Lon: lon, ScaleM: scale,
		Levels: append(make([]Level, 0, 12), p.Parents[:]...)}
	n := int64(1)
	for _, factor := range subdivisions {
		n *= int64(factor)
		d := ticks / n
		i, j := a.X/d, max(0, (a.Y-1)/d)
		cell := g.level(int64(a.Row)*n+j, int64(a.Col)*n+i, 1/float64(n), p.Mean(int(n), int(i), int(j)), "Interpolated (reconstructed from input-cell means)")
		result.Levels = append(result.Levels, cell)
	}
	for i := 1; i < len(result.Levels); i++ {
		if scale*scale >= result.Levels[i-1].NorthSouth*result.Levels[i].NorthSouth {
			break
		}
		result.Selected = i
	}
	result.Ground = p.Eval(float64(a.X)/float64(ticks), areaY(a.Row, float64(a.Y)/float64(ticks)))
	return result, nil
}
