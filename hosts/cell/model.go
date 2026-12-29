package sensory

import (
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const (
	SiteCount         = rules.SiteCount
	SiteMax           = rules.SiteMax
	MomentBudget      = rules.MomentBudget
	ClockEnd          = rules.ClockEnd
	HeadingForward    = rules.HeadingForward
	HeadingBackward   = rules.HeadingBackward
	InitialEnergy     = rules.InitialEnergy
	EnergyCap         = rules.EnergyCap
	BasalCost         = rules.BasalCost
	RunCost           = rules.RunCost
	TumbleCost        = rules.TumbleCost
	FeedCost          = rules.FeedCost
	HoldCost          = rules.HoldCost
	UptakeAmount      = rules.UptakeAmount
	EnergyPerUnit     = rules.EnergyPerUnit
	SubstrateCap      = rules.SubstrateCap
	LedgerCap         = rules.LedgerCap
	LigandSlope       = rules.LigandSlope
	LigandCap         = rules.LigandCap
	AmplitudeUp       = rules.AmplitudeUp
	BandWidth         = rules.BandWidth
	BandCap           = rules.BandCap
	VigorWidth        = rules.VigorWidth
	VigorBandCap      = rules.VigorBandCap
	FeedBand          = rules.FeedBand
	TransductionDelay = rules.TransductionDelay
	StallTolerance    = rules.StallTolerance
)

func ShuffledBands() [BandCap + 1]int64 { return rules.ShuffledBands() }

func LigandAt(site int64, base int64, alphaSite, alphaAmplitude, betaSite, betaAmplitude int64) int64 {
	return rules.LigandAt(site, base, alphaSite, alphaAmplitude, betaSite, betaAmplitude)
}

func IntactBand(raw int64) int64 { return rules.IntactBand(raw) }

func VigorBand(energy int64) int64 { return rules.VigorBand(energy) }
