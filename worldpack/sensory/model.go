// Package sensory is an authored, dimensionless Sol-III single-cell
// experiment. It models one motile cell on a finite one-dimensional lane with
// an authored chemical field, an authored energy budget, and a quantized
// receptor. Every number here is authored. None is a measured species
// constant, and nothing in this package is evidence about historical first
// life.
package sensory

import "github.com/origin-realm/origin/proto/spec"

// The lane is a finite ordered list of dimensionless sites. It is not a
// micrometre grid and carries no declared physical length.
const (
	SiteCount                        = 17
	SiteMax         int64            = SiteCount - 1
	MomentBudget                     = 28
	ClockEnd        spec.WorldMoment = MomentBudget - 1
	HeadingForward  int64            = 1
	HeadingBackward int64            = -1
)

// Authored physiology. Costs and yields are dimensionless energy units.
const (
	InitialEnergy int64 = 40
	EnergyCap     int64 = 64
	BasalCost     int64 = 1
	RunCost       int64 = 2
	TumbleCost    int64 = 1
	FeedCost      int64 = 1
	HoldCost      int64 = 0
	UptakeAmount  int64 = 4
	EnergyPerUnit int64 = 3
	SubstrateCap  int64 = 64
	LedgerCap     int64 = 4096
)

// Authored chemical field. Each source contributes a triangular profile that
// falls by LigandSlope for every site of separation and cannot go negative.
// Contributions add and the total saturates at LigandCap.
const (
	LigandSlope int64 = 8
	LigandCap   int64 = 63
	AmplitudeUp int64 = 56
)

// Authored receptor. The controller never sees the raw field: the declared
// transform divides by BandWidth and saturates at BandCap, so one band covers
// BandWidth raw units and everything at or above BandCap*BandWidth is one
// indistinguishable band.
const (
	BandWidth    int64 = 8
	BandCap      int64 = 7
	VigorWidth   int64 = 16
	VigorBandCap int64 = 4
	FeedBand     int64 = 6

	// TransductionDelay is how many of the cell's own actions separate the
	// site a delivered band describes from the site the cell occupies when it
	// consumes that band. The habitat driver writes the receptor before the
	// resident acts, so the reading a decision receives is the field at the
	// site held before the previous action. It is declared, not hidden.
	TransductionDelay = 1

	// StallTolerance bounds how long the adaptive controller persists on an
	// uninformative gradient before reorienting. It must exceed the
	// transduction delay plus the one-decision reorientation interval, or the
	// controller reverses on its own stale readings instead of on the field.
	StallTolerance = 4
)

// ShuffledBands returns an owned copy of the declared fixed permutation. A
// consumer cannot reconfigure admitted transforms by changing this copy.
func ShuffledBands() [BandCap + 1]int64 { return [BandCap + 1]int64{3, 7, 1, 5, 0, 6, 2, 4} }

// LigandAt is the authored field value at one site for one set of effective
// source amplitudes. It is the only place the field is defined.
func LigandAt(site int64, base int64, alphaSite, alphaAmplitude, betaSite, betaAmplitude int64) int64 {
	value := base + sourceContribution(alphaAmplitude, site-alphaSite) +
		sourceContribution(betaAmplitude, site-betaSite)
	if value > LigandCap {
		value = LigandCap
	}
	if value < 0 {
		value = 0
	}
	return value
}

func sourceContribution(amplitude, separation int64) int64 {
	if separation < 0 {
		separation = -separation
	}
	value := amplitude - LigandSlope*separation
	if value < 0 {
		return 0
	}
	return value
}

// IntactBand is the declared quantization and saturation of the receptor.
func IntactBand(raw int64) int64 {
	if raw < 0 {
		return 0
	}
	band := raw / BandWidth
	if band > BandCap {
		band = BandCap
	}
	return band
}

// VigorBand is the declared quantization of interoceptive energy.
func VigorBand(energy int64) int64 {
	if energy < 0 {
		return 0
	}
	band := energy / VigorWidth
	if band > VigorBandCap {
		band = VigorBandCap
	}
	return band
}
