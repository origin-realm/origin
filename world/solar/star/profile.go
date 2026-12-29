package star

import "math"

// Sample is at the shell midpoint except for the two endpoints.
type Sample struct {
	Radius     float64 `json:"r_over_R"`
	T          float64 `json:"temperature_K"`
	Density    float64 `json:"density_kg_m3"`
	X          float64 `json:"X"`
	Y          float64 `json:"Y"`
	Z          float64 `json:"Z"`
	Convective bool    `json:"convective"`
	Sound      float64 `json:"sound_m_s"`
}

type Snapshot struct {
	Age         float64  `json:"age_Myr"`
	Radius      float64  `json:"radius_m"`
	Luminosity  float64  `json:"luminosity_W"`
	Temperature float64  `json:"effective_temperature_K"`
	Base        float64  `json:"convection_base_r_over_R"`
	CNO         bool     `json:"cno"`
	FractionCN  float64  `json:"cno_power_fraction"`
	PP          float64  `json:"pp_cm-2_s-1"`
	Be          float64  `json:"Be7_cm-2_s-1"`
	Boron       float64  `json:"B8_cm-2_s-1"`
	Layers      []Sample `json:"profile"`
}

func (s *State) Snapshot() Snapshot {
	last := s.Grid[cells-1]
	r, l := math.Exp(last.F[0]), math.Exp(last.F[1])
	v := Snapshot{Age: s.AgeMyr, Radius: r / 100, Luminosity: l / 1e7, Temperature: math.Exp(last.F[3]), CNO: s.CNO,
		Layers: make([]Sample, 0, cells+1)}
	var prev local
	for i, c := range s.Grid {
		a := s.ratesAt(i)
		active := a.rad > a.ad
		if active && prev.rad <= prev.ad && prev.r > r/2 && v.Base == 0 {
			d := prev.ad - prev.rad
			v.Base = (prev.r + (a.r-prev.r)*d/(d+a.rad-a.ad)) / r
		}
		f := dm(i) / (4 * pi * au * au)
		v.PP += a.pp * f
		v.Be += a.be * f
		v.Boron += a.boron * f
		v.FractionCN += a.cn * dm(i) / l
		radius := a.r / r
		if i == 0 {
			radius = 0
		} // constant central ball
		v.Layers = append(v.Layers, Sample{radius, a.t, a.rho * 1e3, c.X, 1 - c.X - c.Z, c.Z, active, math.Sqrt(a.gamma*a.p/a.rho) / 100})
		prev = a
	}
	p := math.Exp(last.F[2])
	g := s.eos(p, v.Temperature, last.X, last.Z)
	_, rad := transport(g, opacity(v.Temperature, g.rho, last.X, last.Z), p, v.Temperature, mass, r, l, s.Alpha)
	v.Layers = append(v.Layers, Sample{1, v.Temperature, g.rho * 1e3, last.X, 1 - last.X - last.Z, last.Z, rad > g.ad, math.Sqrt(g.gamma*p/g.rho) / 100})
	return v
}

func (s Snapshot) SoundAt(radius float64) float64 {
	if radius < 0 || radius > 1 {
		return math.NaN()
	}
	for i := 1; i < len(s.Layers); i++ {
		a, b := s.Layers[i-1], s.Layers[i]
		if b.Radius >= radius {
			return a.Sound + (b.Sound-a.Sound)*(radius-a.Radius)/(b.Radius-a.Radius)
		}
	}
	return math.NaN()
}
