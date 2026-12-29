package memory

import "math"

// Advice is a judgment about the consequences of attempting a choice.
type Advice struct {
	Risk     float64 // Estimated probability of harm.
	Harmful  bool    // The first choice is to decline when Risk exceeds one half.
	Decisive bool    // The evidence supports one side at odds of at least 3:1.
	// Probe marks a declined choice whose actual harmless outcome, if witnessed
	// now, would change the next first choice for exactly these cues. It does not
	// authorize acting or imply that probing would be safe.
	Probe bool
}

// Adaptive learns from witnessed outcomes without being given a rule or a
// change signal. The possible explanations are a constant outcome or harm
// associated with either polarity of one cue, plus an uninformative outcome.
// It stores only their current weights, not a history of questions or answers.
//
// The zero value is ready to use. Callers must keep cue order and width stable
// and serialize Witness with other calls.
type Adaptive struct {
	factors     []adaptivePair // A constant pair, then one pair per cue.
	unexplained float64
}

type adaptivePair struct {
	same, opposite float64
}

const (
	// A single contradictory outcome is possible under any directional
	// explanation. A little support also remains available to other cues and
	// to the opposite direction of a cue that had previously been explanatory.
	adaptiveNoise        = 0.10
	adaptiveHit          = 1 - adaptiveNoise
	adaptiveShare        = 0.02
	adaptiveReverse      = 0.015
	adaptiveKeep         = 1 - adaptiveShare - adaptiveReverse
	adaptiveUnknownPrior = 0.25
	adaptiveDecisiveRisk = 0.75
	adaptiveRiskScale    = 1e12
)

// NewAdaptive creates a memory with no observations.
func NewAdaptive() *Adaptive { return &Adaptive{} }

// Predict reads the current judgment without learning, even when it reports
// a probe. Before the first witness or at a mismatched width it returns neutral
// advice.
func (a *Adaptive) Predict(cues []bool) Advice {
	if len(a.factors) == 0 || len(cues) != len(a.factors)-1 {
		return Advice{Risk: 0.5}
	}

	mass := a.mass(cues, nil)
	risk := mass.risk()
	advice := Advice{
		Risk:     risk,
		Harmful:  risk > 0.5,
		Decisive: risk >= adaptiveDecisiveRisk || risk <= 1-adaptiveDecisiveRisk,
	}
	if advice.Harmful {
		// Forecast the same observation update Witness would perform, without
		// writing state. In particular, a tie changes the first choice.
		harmless := a.condition(mass, false)
		advice.Probe = a.mass(cues, &harmless).risk() <= 0.5
	}
	return advice
}

// Witness learns from an outcome that actually occurred. The first observation
// fixes the width, including an empty set of cues. Later observations of any
// other width are ignored.
func (a *Adaptive) Witness(cues []bool, harmful bool) {
	if len(a.factors) == 0 {
		a.factors = make([]adaptivePair, len(cues)+1)
		prior := a.directionalPrior()
		for i := range a.factors {
			a.factors[i] = adaptivePair{same: prior, opposite: prior}
		}
		a.unexplained = adaptiveUnknownPrior
	}
	if len(cues) != len(a.factors)-1 {
		return
	}

	update := a.condition(a.mass(cues, nil), harmful)
	for i, pair := range a.factors {
		a.factors[i] = update.project(pair, i == 0 || cues[i-1])
	}
	a.unexplained = update.unexplained
}

func (a *Adaptive) directionalPrior() float64 {
	return (1 - adaptiveUnknownPrior) / (2 * float64(len(a.factors)))
}

type adaptiveMass struct {
	harmful, harmless, unexplained float64
}

func (m adaptiveMass) risk() float64 {
	total := m.harmful + m.harmless + m.unexplained
	risk := 0.5 + (0.5-adaptiveNoise)*(m.harmful-m.harmless)/total
	// Discard summation roundoff before either a judgment or a probe can use
	// it as evidence. In particular, genuinely opposed weights stay neutral.
	return math.Round(risk*adaptiveRiskScale) / adaptiveRiskScale
}

func (a *Adaptive) mass(cues []bool, update *adaptiveUpdate) adaptiveMass {
	mass := adaptiveMass{unexplained: a.unexplained}
	if update != nil {
		mass.unexplained = update.unexplained
	}
	for i, pair := range a.factors {
		cue := i == 0 || cues[i-1]
		if update != nil {
			pair = update.project(pair, cue)
		}
		if cue {
			mass.harmful += pair.same
			mass.harmless += pair.opposite
		} else {
			mass.harmful += pair.opposite
			mass.harmless += pair.same
		}
	}
	return mass
}

// An update first conditions the experts on the outcome, then mixes in
// alternatives for the next prediction. Both real and hypothetical updates
// use this same projection. Explicit float64 conversions in the update round
// products before addition even on targets that can fuse a multiply and add.
type adaptiveUpdate struct {
	harmful     bool
	hit, miss   float64
	share       float64
	unexplained float64
}

func (a *Adaptive) condition(mass adaptiveMass, harmful bool) adaptiveUpdate {
	matching, mismatching := mass.harmful, mass.harmless
	if !harmful {
		matching, mismatching = mismatching, matching
	}
	matchingEvidence := float64(adaptiveHit * matching)
	mismatchingEvidence := float64(adaptiveNoise * mismatching)
	unexplainedEvidence := float64(0.5 * mass.unexplained)
	normalizer := 1 / (matchingEvidence + mismatchingEvidence + unexplainedEvidence)
	return adaptiveUpdate{
		harmful:     harmful,
		hit:         adaptiveHit * normalizer,
		miss:        adaptiveNoise * normalizer,
		share:       adaptiveShare * a.directionalPrior(),
		unexplained: float64((1-adaptiveShare)*unexplainedEvidence*normalizer) + adaptiveShare*adaptiveUnknownPrior,
	}
}

func (u adaptiveUpdate) project(pair adaptivePair, cue bool) adaptivePair {
	if cue == u.harmful {
		pair.same *= u.hit
		pair.opposite *= u.miss
	} else {
		pair.same *= u.miss
		pair.opposite *= u.hit
	}
	return adaptivePair{
		same:     float64(adaptiveKeep*pair.same) + float64(adaptiveReverse*pair.opposite) + u.share,
		opposite: float64(adaptiveKeep*pair.opposite) + float64(adaptiveReverse*pair.same) + u.share,
	}
}
