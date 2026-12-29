// Package observations provides benchmarks for the Sun that are derived from
// observations, not from the solar model being tested.
package observations

// Point is a helioseismic inference of the adiabatic sound speed at Radius
// (r/R☉, dimensionless). Speed is in m/s.
type Point struct {
	Radius float64
	Speed  float64
}

// Sound contains selected SOHO/MDI inversion results in increasing radius
// order (Basu, Pinsonneault & Bahcall 2000, Table 2). Treat it as read-only.
var Sound = []Point{
	{Radius: 0.0672421, Speed: 511757},
	{Radius: 0.103240, Speed: 506842},
	{Radius: 0.201621, Speed: 453526},
	{Radius: 0.290019, Speed: 395792},
	{Radius: 0.403759, Speed: 337380},
	{Radius: 0.517591, Speed: 292897},
	{Radius: 0.593468, Speed: 267442},
	{Radius: 0.706965, Speed: 226716},
	{Radius: 0.719541, Speed: 220133},
	{Radius: 0.795369, Speed: 178693},
	{Radius: 0.883841, Speed: 126732},
	{Radius: 0.934217, Speed: 91115.7},
}

// These source-equivalent fluxes (cm⁻² s⁻¹ at Earth distance) sum all active
// flavors. The values are experimental central estimates; see README.md for
// uncertainties and the flavor-conversion assumptions.
const (
	PP  float64 = 6.1e10 // Borexino Phase II (2018), Table 2
	Be7 float64 = 4.99e9 // Borexino Phase II (2018), Table 2
	B8  float64 = 5.25e6 // SNO combined phases (2013), Table VII
)
