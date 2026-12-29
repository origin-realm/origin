// Package orbit exposes the original solar example's orbital model API.
package orbit

import model "github.com/origin-realm/origin/world/solar/orbit"

const (
	Steps                = model.Steps
	InitialJulianDateTDB = model.InitialJulianDateTDB
	NominalLuminosityW   = model.NominalLuminosityW
)

type (
	Vec    = model.Vec
	State  = model.State
	Result = model.Result
	Row    = model.Row
)

func Initial() State                     { return model.Initial() }
func Advance(s State) (State, error)     { return model.Advance(s) }
func Elements(s State) Result            { return model.Elements(s) }
func Compare(s State) []Row              { return model.Compare(s) }
func SunLongitudeOfDate(s State) float64 { return model.SunLongitudeOfDate(s) }

func IntegrateDay(s State, days float64, substeps int) (State, error) {
	return model.IntegrateDay(s, days, substeps)
}

func IntegrateEphemerisStep(s State, days float64) (State, error) {
	return model.IntegrateEphemerisStep(s, days)
}

func Daily(r Result, luminosityW, latitudeDeg, day float64) float64 {
	return model.Daily(r, luminosityW, latitudeDeg, day)
}
