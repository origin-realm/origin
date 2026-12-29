package sensory

import (
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	AionID                = rules.AionID
	ResourceBodyAionID    = rules.ResourceBodyAionID
	RunID                 = rules.RunID
	Cell                  = rules.Cell
	CellSelf              = rules.CellSelf
	CellIncarnation       = rules.CellIncarnation
	CellMind              = rules.CellMind
	LaneLocation          = rules.LaneLocation
	ProfileID             = rules.ProfileID
	DriverImplementation  = rules.DriverImplementation
	RunImplementation     = rules.RunImplementation
	TumbleImplementation  = rules.TumbleImplementation
	FeedImplementation    = rules.FeedImplementation
	HoldImplementation    = rules.HoldImplementation
	IntactBandTransform   = rules.IntactBandTransform
	AbsentBandTransform   = rules.AbsentBandTransform
	ShuffledBandTransform = rules.ShuffledBandTransform
	VigorBandTransform    = rules.VigorBandTransform
	VerbForcing           = rules.VerbForcing
	VerbRun               = rules.VerbRun
	VerbTumble            = rules.VerbTumble
	VerbFeed              = rules.VerbFeed
	VerbHold              = rules.VerbHold
	LawForcing            = rules.LawForcing
	LawRun                = rules.LawRun
	LawTumble             = rules.LawTumble
	LawFeed               = rules.LawFeed
	LawHold               = rules.LawHold
	SitePath              = rules.SitePath
	HeadingPath           = rules.HeadingPath
	EnergyPath            = rules.EnergyPath
	CollapsedPath         = rules.CollapsedPath
	MotorPath             = rules.MotorPath
	SensorPath            = rules.SensorPath
	IntakePath            = rules.IntakePath
	SpendPath             = rules.SpendPath
	ClampHighPath         = rules.ClampHighPath
	ClampLowPath          = rules.ClampLowPath
	DrawnPath             = rules.DrawnPath
	AlphaSitePath         = rules.AlphaSitePath
	AlphaLigandPath       = rules.AlphaLigandPath
	AlphaSubstratePath    = rules.AlphaSubstratePath
	BetaSitePath          = rules.BetaSitePath
	BetaLigandPath        = rules.BetaLigandPath
	BetaSubstratePath     = rules.BetaSubstratePath
	BasePath              = rules.BasePath
	SwitchPath            = rules.SwitchPath
	SubjectSite           = rules.SubjectSite
	SubjectHeading        = rules.SubjectHeading
	SubjectEnergy         = rules.SubjectEnergy
	SubjectCollapsed      = rules.SubjectCollapsed
	SubjectMotor          = rules.SubjectMotor
	SubjectSensor         = rules.SubjectSensor
	SubjectIntake         = rules.SubjectIntake
	SubjectSpend          = rules.SubjectSpend
	SubjectClampHigh      = rules.SubjectClampHigh
	SubjectClampLow       = rules.SubjectClampLow
	SubjectDrawn          = rules.SubjectDrawn
	SubjectAlphaSite      = rules.SubjectAlphaSite
	SubjectAlphaLigand    = rules.SubjectAlphaLigand
	SubjectAlphaSubstrate = rules.SubjectAlphaSubstrate
	SubjectBetaSite       = rules.SubjectBetaSite
	SubjectBetaLigand     = rules.SubjectBetaLigand
	SubjectBetaSubstrate  = rules.SubjectBetaSubstrate
	SubjectBase           = rules.SubjectBase
	SubjectSwitch         = rules.SubjectSwitch
)

func Realm(config Config, field Field) (spec.Realm, error) { return rules.Realm(config, field) }

func Scripture(realm spec.Realm) ([]byte, error) { return rules.Scripture(realm) }
