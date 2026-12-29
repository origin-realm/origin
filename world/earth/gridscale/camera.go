package gridscale

import "math"

type Camera struct{ lat, lon, s, c, radius float64 }

func NewCamera(lat, lon float64) Camera {
	return defaultGeometry.camera(lat, lon)
}

// NewCameraVersion is useful when replaying a serialized patch by itself.
func NewCameraVersion(version string, lat, lon float64) (Camera, error) {
	g, err := geometryFor(version)
	if err != nil {
		return Camera{}, err
	}
	return g.camera(lat, lon), nil
}

// Camera projects metres under the geometry already pinned to the world.
func (w *World) Camera(lat, lon float64) Camera {
	return w.geometry.camera(lat, lon)
}

func (g geometry) camera(lat, lon float64) Camera {
	s, c := math.Sincos(lat * math.Pi / 180)
	if math.Abs(lat) == 90 {
		lon = 0
		c = 0
	}
	return Camera{lat, lon, s, c, g.radius}
}
func (a Camera) Unproject(east, north float64) (float64, float64, bool) {
	if east == 0 && north == 0 {
		return a.lat, a.lon, true
	}
	x, y := east/a.radius, north/a.radius
	q := 1 - x*x - y*y
	if q < 0 {
		return 0, 0, false
	}
	k := math.Sqrt(q)
	b := a.c*k - a.s*y
	lat := math.Atan2(a.s*k+a.c*y, math.Hypot(b, x)) * 180 / math.Pi
	lon := canonicalLon(a.lon) + math.Atan2(x, b)*180/math.Pi
	if lon >= 180 {
		lon -= 360
	}
	if lon < -180 {
		lon += 360
	}
	return lat, lon, true
}
