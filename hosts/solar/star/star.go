// Package star exposes the original solar example's stellar model API.
package star

import model "github.com/origin-realm/origin/world/solar/star"

const (
	Steps              = model.Steps
	EndMyr             = model.EndMyr
	NominalRadiusM     = model.NominalRadiusM
	NominalLuminosityW = model.NominalLuminosityW
	PhotosphericZX     = model.PhotosphericZX
)

type (
	Config   = model.Config
	Sample   = model.Sample
	Snapshot = model.Snapshot
	Sources  = model.Sources
	State    = model.State
	Trial    = model.Trial
)

func Initial(c Config) (State, error)    { return model.Initial(c) }
func InitialSF3(c Config) (State, error) { return model.InitialSF3(c) }
func Calibrated() Config                 { return model.Calibrated() }
func CalibratedSF3() Config              { return model.CalibratedSF3() }
func Calibrate() ([]Trial, error)        { return model.Calibrate() }
func CalibrateSF3() ([]Trial, error)     { return model.CalibrateSF3() }
