package sensory

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// Bindings installs the five authored laws and the four declared receptor
// projections. Every world change in this example passes through one of them.
func Bindings() kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			DriverImplementation: forcing,
			RunImplementation:    runLaw,
			TumbleImplementation: tumbleLaw,
			FeedImplementation:   feedLaw,
			HoldImplementation:   holdLaw,
		},
		Transforms: map[string]genesis.ObservationTransform{
			IntactBandTransform:   intactBandTransform,
			AbsentBandTransform:   absentBandTransform,
			ShuffledBandTransform: shuffledBandTransform,
			VigorBandTransform:    vigorBandTransform,
		},
	}
}

// forcing is the habitat driver. It runs every moment through the declared
// driver, before any resident action, and it never reads a resident choice: the
// basal charge and the receptor update happen whether or not a controller acts.
func forcing(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	site, err := readWhole(invocation, SubjectSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	energy, err := readWhole(invocation, SubjectEnergy)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	collapsed, err := readWhole(invocation, SubjectCollapsed)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	spend, err := readWhole(invocation, SubjectSpend)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	clampLow, err := readWhole(invocation, SubjectClampLow)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	base, err := readWhole(invocation, SubjectBase)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	alphaSite, err := readWhole(invocation, SubjectAlphaSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	alphaLigand, err := readWhole(invocation, SubjectAlphaLigand)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	betaSite, err := readWhole(invocation, SubjectBetaSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	betaLigand, err := readWhole(invocation, SubjectBetaLigand)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	switchMoment, err := readWhole(invocation, SubjectSwitch)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}

	alphaAmplitude, betaAmplitude := EffectiveAmplitudes(invocation.Moment, switchMoment, alphaLigand, betaLigand)
	sensor := LigandAt(site, base, alphaSite, alphaAmplitude, betaSite, betaAmplitude)
	if collapsed == 0 {
		// A collapsed body pays nothing more. While it lives, the basal charge
		// is unconditional and its unpayable remainder is recorded, never
		// silently forgiven.
		if energy >= BasalCost {
			energy -= BasalCost
			spend += BasalCost
		} else {
			spend += energy
			clampLow += BasalCost - energy
			energy = 0
		}
		if energy == 0 {
			collapsed = 1
		}
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		SubjectSensor: sensor, SubjectEnergy: energy, SubjectCollapsed: collapsed,
		SubjectSpend: spend, SubjectClampLow: clampLow,
	}}, nil
}

// EffectiveAmplitudes applies the authored emission switch. Before the switch
// moment each source emits its declared amplitude; from that moment the two
// emissions exchange. Substrate does not move.
func EffectiveAmplitudes(moment spec.WorldMoment, switchMoment, alpha, beta int64) (int64, int64) {
	if switchMoment > 0 && int64(moment) >= switchMoment {
		return beta, alpha
	}
	return alpha, beta
}

func runLaw(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	site, heading, energy, spend, err := motorFacts(invocation, SubjectSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if energy < RunCost {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "insufficient energy")
	}
	next := site + heading
	if next < 0 || next > SiteMax {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "lane boundary")
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		SubjectSite: next, SubjectEnergy: energy - RunCost, SubjectSpend: spend + RunCost,
	}}, nil
}

func tumbleLaw(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	_, heading, energy, spend, err := motorFacts(invocation, "")
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if energy < TumbleCost {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "insufficient energy")
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		SubjectHeading: -heading, SubjectEnergy: energy - TumbleCost, SubjectSpend: spend + TumbleCost,
	}}, nil
}

// motorFacts collects the shared motor preconditions. The movement ablation is
// a declared body fact, so it refuses both translation and reorientation.
func motorFacts(invocation genesis.LawInvocation, sitePath string) (site, heading, energy, spend int64, err error) {
	collapsed, err := readWhole(invocation, SubjectCollapsed)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if collapsed != 0 {
		return 0, 0, 0, 0, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "collapsed body")
	}
	motor, err := readWhole(invocation, SubjectMotor)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if motor == 0 {
		return 0, 0, 0, 0, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "motor disabled")
	}
	if heading, err = readWhole(invocation, SubjectHeading); err != nil {
		return 0, 0, 0, 0, err
	}
	if energy, err = readWhole(invocation, SubjectEnergy); err != nil {
		return 0, 0, 0, 0, err
	}
	if spend, err = readWhole(invocation, SubjectSpend); err != nil {
		return 0, 0, 0, 0, err
	}
	if sitePath != "" {
		if site, err = readWhole(invocation, sitePath); err != nil {
			return 0, 0, 0, 0, err
		}
	}
	return site, heading, energy, spend, nil
}

func feedLaw(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	collapsed, err := readWhole(invocation, SubjectCollapsed)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if collapsed != 0 {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "collapsed body")
	}
	site, err := readWhole(invocation, SubjectSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	energy, err := readWhole(invocation, SubjectEnergy)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if energy < FeedCost {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "insufficient energy")
	}
	alphaSite, err := readWhole(invocation, SubjectAlphaSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	alphaSubstrate, err := readWhole(invocation, SubjectAlphaSubstrate)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	betaSite, err := readWhole(invocation, SubjectBetaSite)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	betaSubstrate, err := readWhole(invocation, SubjectBetaSubstrate)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	intake, err := readWhole(invocation, SubjectIntake)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	spend, err := readWhole(invocation, SubjectSpend)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	drawn, err := readWhole(invocation, SubjectDrawn)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	clampHigh, err := readWhole(invocation, SubjectClampHigh)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}

	take := int64(0)
	switch {
	case site == alphaSite && alphaSubstrate > 0:
		take = smaller(UptakeAmount, alphaSubstrate)
		alphaSubstrate -= take
	case site == betaSite && betaSubstrate > 0:
		take = smaller(UptakeAmount, betaSubstrate)
		betaSubstrate -= take
	default:
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "no substrate within reach")
	}
	gain := take * EnergyPerUnit
	energy = energy - FeedCost + gain
	if energy > EnergyCap {
		clampHigh += energy - EnergyCap
		energy = EnergyCap
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		SubjectEnergy: energy, SubjectAlphaSubstrate: alphaSubstrate, SubjectBetaSubstrate: betaSubstrate,
		SubjectIntake: intake + gain, SubjectSpend: spend + FeedCost,
		SubjectDrawn: drawn + take, SubjectClampHigh: clampHigh,
	}}, nil
}

func holdLaw(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	collapsed, err := readWhole(invocation, SubjectCollapsed)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if collapsed != 0 {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "collapsed body")
	}
	spend, err := readWhole(invocation, SubjectSpend)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectSpend: spend + HoldCost}}, nil
}

func intactBandTransform(invocation genesis.ObservationInvocation) (any, error) {
	raw, err := sensedRaw(invocation, "chemoreception", LigandCap)
	if err != nil {
		return nil, err
	}
	return IntactBand(raw), nil
}

// absentBandTransform is the sensory-removal control. The receptor is present
// and the profile still delivers a field; it simply carries no information.
func absentBandTransform(invocation genesis.ObservationInvocation) (any, error) {
	if _, err := sensedRaw(invocation, "chemoreception", LigandCap); err != nil {
		return nil, err
	}
	return int64(0), nil
}

// shuffledBandTransform preserves the band alphabet and destroys its order, so
// a controller still receives the same number of distinguishable states.
func shuffledBandTransform(invocation genesis.ObservationInvocation) (any, error) {
	raw, err := sensedRaw(invocation, "chemoreception", LigandCap)
	if err != nil {
		return nil, err
	}
	return ShuffledBands()[IntactBand(raw)], nil
}

func vigorBandTransform(invocation genesis.ObservationInvocation) (any, error) {
	raw, err := sensedRaw(invocation, "interoception", EnergyCap)
	if err != nil {
		return nil, err
	}
	return VigorBand(raw), nil
}

func sensedRaw(invocation genesis.ObservationInvocation, channel string, maximum int64) (int64, error) {
	offered := false
	for _, available := range invocation.Channels {
		if available == channel {
			offered = true
		}
	}
	if !offered {
		return 0, fmt.Errorf("sensory: profile %q offers no %s channel", invocation.ProfileID, channel)
	}
	value, ok := invocation.Value.(int64)
	if !ok {
		return 0, fmt.Errorf("sensory: receptor requires int64, got %T", invocation.Value)
	}
	if value < 0 || value > maximum {
		return 0, fmt.Errorf("sensory: receptor input %d lies outside the declared range 0..%d", value, maximum)
	}
	return value, nil
}

func readWhole(invocation genesis.LawInvocation, path string) (int64, error) {
	value, ok := invocation.Reads[path]
	if !ok {
		return 0, fmt.Errorf("sensory: missing read %s", path)
	}
	return number(value)
}

func number(value any) (int64, error) {
	switch typed := value.(type) {
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case float64:
		exact := int64(typed)
		if float64(exact) == typed {
			return exact, nil
		}
	case json.Number:
		return typed.Int64()
	}
	return 0, fmt.Errorf("sensory: %v (%T) is not whole", value, value)
}

func smaller(left, right int64) int64 {
	if left < right {
		return left
	}
	return right
}
