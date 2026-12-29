package sensory

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// Scenario names one authored habitat. Each is a fixed arrangement of the two
// authored sources; none is a measured environment.
type Scenario string

const (
	// ScenarioAligned puts signal and substrate on the same source, up-lane of
	// the cell, with the cell's initial heading pointing away from it.
	ScenarioAligned Scenario = "aligned"
	// ScenarioMirrored is the exact lane mirror of aligned: the same field
	// reflected about the centre site with the initial heading reflected too.
	ScenarioMirrored Scenario = "mirrored"
	// ScenarioConstant raises a uniform background and emits no gradient. The
	// substrate is present but the signal carries no spatial information.
	ScenarioConstant Scenario = "constant"
	// ScenarioDecoupled emits the signal from a source with no substrate and
	// hides the substrate under a silent source on the other side.
	ScenarioDecoupled Scenario = "decoupled"
	// ScenarioShifting holds substrate at both sources and moves the emission
	// from one to the other at the declared switch moment.
	ScenarioShifting Scenario = "shifting"
	// ScenarioUptakeRequired places four finite substrate units at the cell's
	// starting site. With BodyResourceDependent, uptake is necessary to survive
	// the budget even without movement. It is separate from the original suite.
	ScenarioUptakeRequired Scenario = "uptake-required"
	ScenarioDimensioned    Scenario = "dimensioned-source-v1"
	ScenarioProducer       Scenario = "producer-source-v1"
)

// Policy names one controller. All policies receive the same permitted
// observations, the same four choices and the same costs.
type Policy string

const (
	PolicyBaseline Policy = "baseline"
	PolicyAdaptive Policy = "adaptive"
	PolicyBlind    Policy = "blind"
)

// SensorMode names one declared receptor projection. The mode is part of the
// sealed world declaration, not a controller setting.
type SensorMode string

const (
	SensorIntact   SensorMode = "intact"
	SensorAbsent   SensorMode = "absent"
	SensorShuffled SensorMode = "shuffled"
)

// Field is the complete authored habitat arrangement for one scenario. It is
// derived from the scenario name alone on the sealed path; tests may vary a
// concealed member to build an information-boundary control.
type Field struct {
	Base           int64 `json:"base"`
	AlphaSite      int64 `json:"alpha_site"`
	AlphaLigand    int64 `json:"alpha_ligand"`
	AlphaSubstrate int64 `json:"alpha_substrate"`
	BetaSite       int64 `json:"beta_site"`
	BetaLigand     int64 `json:"beta_ligand"`
	BetaSubstrate  int64 `json:"beta_substrate"`
	SwitchMoment   int64 `json:"switch_moment"`
	StartSite      int64 `json:"start_site"`
	StartHeading   int64 `json:"start_heading"`
}

// Config is the complete sealed experiment. Its canonical digest is written
// into the resident's own memory so a swapped configuration cannot be replayed
// against an unrelated history.
type Config struct {
	Body        BodyKind   `json:"body,omitempty"`
	Scenario    Scenario   `json:"scenario"`
	Policy      Policy     `json:"policy"`
	Sensor      SensorMode `json:"sensor"`
	Motor       bool       `json:"motor"`
	Adaptation  bool       `json:"adaptation"`
	EntropySeed uint64     `json:"entropy_seed"`
	Seal        spec.Hash  `json:"seal"`
}

// DefaultEntropySeed is the pinned seed for the blind control. The blind
// policy's draws are a declared counter-based pseudo-random sequence over this
// seed and the moment; the world itself declares no chance.
const DefaultEntropySeed uint64 = 0x5EED_50111FE_0001

var scenarios = map[Scenario]Field{
	ScenarioProducer: {
		AlphaSite: 8, AlphaLigand: 56, AlphaSubstrate: 4,
		BetaSite: 2, StartSite: 8, StartHeading: HeadingForward,
	},
	ScenarioDimensioned: {
		AlphaSite: 8, AlphaLigand: 56, AlphaSubstrate: 6,
		BetaSite: 2, StartSite: 8, StartHeading: HeadingForward,
	},
	ScenarioUptakeRequired: {
		Base: 0, AlphaSite: 8, AlphaLigand: AmplitudeUp, AlphaSubstrate: 4,
		BetaSite: 2, BetaLigand: 0, BetaSubstrate: 0,
		SwitchMoment: 0, StartSite: 8, StartHeading: HeadingForward,
	},
	ScenarioAligned: {
		Base: 0, AlphaSite: 14, AlphaLigand: AmplitudeUp, AlphaSubstrate: 16,
		BetaSite: 2, BetaLigand: 0, BetaSubstrate: 0,
		SwitchMoment: 0, StartSite: 8, StartHeading: HeadingBackward,
	},
	ScenarioMirrored: {
		Base: 0, AlphaSite: 2, AlphaLigand: AmplitudeUp, AlphaSubstrate: 16,
		BetaSite: 14, BetaLigand: 0, BetaSubstrate: 0,
		SwitchMoment: 0, StartSite: 8, StartHeading: HeadingForward,
	},
	ScenarioConstant: {
		Base: 24, AlphaSite: 14, AlphaLigand: 0, AlphaSubstrate: 16,
		BetaSite: 2, BetaLigand: 0, BetaSubstrate: 0,
		SwitchMoment: 0, StartSite: 8, StartHeading: HeadingBackward,
	},
	ScenarioDecoupled: {
		Base: 0, AlphaSite: 14, AlphaLigand: AmplitudeUp, AlphaSubstrate: 0,
		BetaSite: 2, BetaLigand: 0, BetaSubstrate: 16,
		SwitchMoment: 0, StartSite: 8, StartHeading: HeadingBackward,
	},
	ScenarioShifting: {
		Base: 0, AlphaSite: 14, AlphaLigand: AmplitudeUp, AlphaSubstrate: 16,
		BetaSite: 6, BetaLigand: 0, BetaSubstrate: 16,
		SwitchMoment: 12, StartSite: 8, StartHeading: HeadingBackward,
	},
}

// Scenarios lists the original five comparison habitats in a fixed order.
// The separately selected uptake-required witness does not change that suite.
func Scenarios() []Scenario {
	return []Scenario{ScenarioAligned, ScenarioMirrored, ScenarioConstant, ScenarioDecoupled, ScenarioShifting}
}

// Policies lists the controllers in a fixed order.
func Policies() []Policy { return []Policy{PolicyBaseline, PolicyAdaptive, PolicyBlind} }

// FieldFor returns the authored habitat for one scenario.
func FieldFor(scenario Scenario) (Field, error) {
	field, declared := scenarios[scenario]
	if !declared {
		return Field{}, fmt.Errorf("sensory: scenario %q is not authored", scenario)
	}
	return field, nil
}

// Valid refuses a habitat that leaves the authored bounds. Every sealed and
// test-varied Field passes through it before a realm is built.
func (field Field) Valid() error {
	inLane := func(site int64) bool { return site >= 0 && site <= SiteMax }
	if !inLane(field.AlphaSite) || !inLane(field.BetaSite) || !inLane(field.StartSite) {
		return errors.New("sensory: a source or the cell lies outside the lane")
	}
	if field.AlphaSite == field.BetaSite {
		return errors.New("sensory: the two sources share one site")
	}
	if field.Base < 0 || field.Base > LigandCap ||
		field.AlphaLigand < 0 || field.AlphaLigand > LigandCap ||
		field.BetaLigand < 0 || field.BetaLigand > LigandCap {
		return errors.New("sensory: an emission lies outside the authored field bounds")
	}
	if field.AlphaSubstrate < 0 || field.AlphaSubstrate > SubstrateCap ||
		field.BetaSubstrate < 0 || field.BetaSubstrate > SubstrateCap {
		return errors.New("sensory: a substrate amount lies outside the authored bounds")
	}
	if field.SwitchMoment < 0 || field.SwitchMoment > MomentBudget {
		return errors.New("sensory: the switch moment lies outside the clock")
	}
	if field.StartHeading != HeadingForward && field.StartHeading != HeadingBackward {
		return errors.New("sensory: the initial heading is not one lane direction")
	}
	return nil
}

// NewConfig seals one complete experiment. Every member is explicit; there is
// no defaulted scenario, policy or sensor mode.
func NewConfig(scenario Scenario, policy Policy, sensor SensorMode, motor, adaptation bool, seed uint64) (Config, error) {
	return NewConfigWithBody(BodyDefault, scenario, policy, sensor, motor, adaptation, seed)
}

// NewConfigWithBody seals an explicit body identity with the experiment. The
// default body has exactly the original NewConfig representation and digest.
func NewConfigWithBody(body BodyKind, scenario Scenario, policy Policy, sensor SensorMode, motor, adaptation bool, seed uint64) (Config, error) {
	if (body == BodyProducer) != (scenario == ScenarioProducer) {
		return Config{}, errors.New("sensory: producer body and source must be selected together")
	}
	if (body == BodyDimensioned) != (scenario == ScenarioDimensioned) {
		return Config{}, errors.New("sensory: dimensioned body and source must be selected together")
	}
	if _, err := body.InitialEnergy(); err != nil {
		return Config{}, err
	}
	if _, err := FieldFor(scenario); err != nil {
		return Config{}, err
	}
	switch policy {
	case PolicyBaseline, PolicyAdaptive, PolicyBlind:
	default:
		return Config{}, fmt.Errorf("sensory: policy %q is not implemented", policy)
	}
	switch sensor {
	case SensorIntact, SensorAbsent, SensorShuffled:
	default:
		return Config{}, fmt.Errorf("sensory: sensor mode %q is not declared", sensor)
	}
	config := Config{
		Body: body, Scenario: scenario, Policy: policy, Sensor: sensor,
		Motor: motor, Adaptation: adaptation, EntropySeed: seed,
	}
	seal, err := spec.CanonicalDigest(config)
	if err != nil {
		return Config{}, err
	}
	config.Seal = seal
	return config, nil
}

// Sealed reports whether a loaded configuration still carries its own digest.
func (config Config) Sealed() error {
	if _, err := NewConfigWithBody(config.Body, config.Scenario, config.Policy, config.Sensor, config.Motor, config.Adaptation, config.EntropySeed); err != nil {
		return err
	}
	unsealed := config
	unsealed.Seal = ""
	seal, err := spec.CanonicalDigest(unsealed)
	if err != nil {
		return err
	}
	if seal != config.Seal {
		return errors.New("sensory: sealed configuration does not match its own digest")
	}
	return nil
}

// SensorTransform names the declared projection this configuration installs.
func (config Config) SensorTransform() string {
	switch config.Sensor {
	case SensorAbsent:
		return AbsentBandTransform
	case SensorShuffled:
		return ShuffledBandTransform
	default:
		return IntactBandTransform
	}
}
