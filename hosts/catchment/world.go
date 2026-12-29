// Package catchment hosts an authored, dimensionless freshwater catchment.
package catchment

import (
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

const (
	AionID                = rules.AionID
	RunID                 = rules.RunID
	Keeper                = rules.Keeper
	KeeperSelf            = rules.KeeperSelf
	KeeperIncarnation     = rules.KeeperIncarnation
	KeeperMind            = rules.KeeperMind
	CatchmentLocation     = rules.CatchmentLocation
	ProfileID             = rules.ProfileID
	DriverImplementation  = rules.DriverImplementation
	InspectImplementation = rules.InspectImplementation
	CollectImplementation = rules.CollectImplementation
	ClearImplementation   = rules.ClearImplementation
	RestImplementation    = rules.RestImplementation
	IdentityTransform     = rules.IdentityTransform
	VerbForcing           = rules.VerbForcing
	VerbInspect           = rules.VerbInspect
	VerbCollect           = rules.VerbCollect
	VerbClear             = rules.VerbClear
	VerbRest              = rules.VerbRest
	LawForcing            = rules.LawForcing
	LawInspect            = rules.LawInspect
	LawCollect            = rules.LawCollect
	LawClear              = rules.LawClear
	LawRest               = rules.LawRest
	ReservePath           = rules.ReservePath
	EffortPath            = rules.EffortPath
	StorePath             = rules.StorePath
	ObstructionPath       = rules.ObstructionPath
	ReadingPath           = rules.ReadingPath
	SubjectReserve        = rules.SubjectReserve
	SubjectEffort         = rules.SubjectEffort
	SubjectStore          = rules.SubjectStore
	SubjectObstruction    = rules.SubjectObstruction
	SubjectReading        = rules.SubjectReading
	InitialReserve        = rules.InitialReserve
	InitialEffort         = rules.InitialEffort
	InitialStore          = rules.InitialStore
	InitialObstruction    = rules.InitialObstruction
	NoReading             = rules.NoReading
	ReserveCap            = rules.ReserveCap
	EffortCap             = rules.EffortCap
	StoreCap              = rules.StoreCap
	InspectCost           = rules.InspectCost
	CollectCost           = rules.CollectCost
	ClearCost             = rules.ClearCost
	CollectAmount         = rules.CollectAmount
	RestAmount            = rules.RestAmount
	RainClear             = rules.RainClear
	RainObstructed        = rules.RainObstructed
	MomentBudget          = rules.MomentBudget
	ClockEnd              = rules.ClockEnd
)

// RainMoments is the legacy author's rain table.
var RainMoments = rules.RainMoments

func Realm() spec.Realm { return rules.Realm() }

func RealmVariant(obstruction, store int64) spec.Realm {
	return rules.RealmVariant(obstruction, store)
}

func Scripture(realm spec.Realm) ([]byte, error) { return rules.Scripture(realm) }
