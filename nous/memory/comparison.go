package memory

import "fmt"

// CueForecast is the advice of both models before seeing the current outcome.
type CueForecast struct {
	Adaptive    Advice
	Interaction Advice
}

// CueScores summarizes a set of rows. Rows includes unlabeled rows, while
// Observed and the squared error totals count only rows with actual outcomes.
type CueScores struct {
	Rows                    uint64
	Observed                uint64
	AdaptiveSquaredError    float64
	InteractionSquaredError float64
}

// MeanSquaredError returns the mean squared error of each model's Risk
// against the observed outcome (1 for harmful, 0 otherwise). With no observed
// outcomes, both means are zero and ok is false.
func (s CueScores) MeanSquaredError() (adaptive, interaction float64, ok bool) {
	if s.Observed == 0 {
		return 0, 0, false
	}
	count := float64(s.Observed)
	return s.AdaptiveSquaredError / count, s.InteractionSquaredError / count, true
}

// CueComparison compares two models on the same ordered stream of named
// Boolean cues. Both models see each row before either may learn from it, and
// both receive the same outcome on a labeled learning row. This compares
// forecasts on a fixed log; it does not simulate how using either model's
// advice would change choices or outcomes.
//
// Construct a comparison with NewCueComparison. Do not copy it or use it
// concurrently.
type CueComparison struct {
	names          []string
	adaptive       Adaptive
	interaction    Interaction
	learningScores CueScores
	holdoutScores  CueScores
}

// NewCueComparison constructs a comparison with no observations. It copies
// the names in the given order, which fixes the models' cue order. Names must
// be nonempty and unique, and at least one name is required.
func NewCueComparison(names []string) (*CueComparison, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("memory: cue comparison requires at least one name")
	}
	seen := make(map[string]struct{}, len(names))
	for i, name := range names {
		if name == "" {
			return nil, fmt.Errorf("memory: cue name at index %d is empty", i)
		}
		if _, exists := seen[name]; exists {
			return nil, fmt.Errorf("memory: duplicate cue name %q", name)
		}
		seen[name] = struct{}{}
	}
	return &CueComparison{names: append([]string(nil), names...)}, nil
}

// Learn forecasts a row, then scores and teaches both models if harmful is
// non-nil. A nil outcome counts the row without scoring or teaching. The cue
// map must contain exactly the names supplied to NewCueComparison. An invalid
// row does not change the models or scores.
func (c *CueComparison) Learn(cues map[string]bool, harmful *bool) (CueForecast, error) {
	return c.compare(cues, harmful, true)
}

// Holdout forecasts and counts a row as Learn does, but never teaches either
// model. The models are frozen across consecutive Holdout calls, not across
// intervening Learn calls.
func (c *CueComparison) Holdout(cues map[string]bool, harmful *bool) (CueForecast, error) {
	return c.compare(cues, harmful, false)
}

func (c *CueComparison) compare(cues map[string]bool, harmful *bool, learn bool) (CueForecast, error) {
	if c == nil || len(c.names) == 0 {
		return CueForecast{}, fmt.Errorf("memory: use NewCueComparison before comparing cues")
	}
	if len(cues) != len(c.names) {
		return CueForecast{}, fmt.Errorf("memory: row has %d cues; expected %d", len(cues), len(c.names))
	}
	values := make([]bool, len(c.names))
	for i, name := range c.names {
		value, exists := cues[name]
		if !exists {
			return CueForecast{}, fmt.Errorf("memory: row is missing cue %q", name)
		}
		values[i] = value
	}
	forecast := CueForecast{
		Adaptive:    c.adaptive.Predict(values),
		Interaction: c.interaction.Predict(values),
	}
	scores := &c.holdoutScores
	if learn {
		scores = &c.learningScores
	}
	scores.Rows++
	if harmful == nil {
		return forecast, nil
	}

	observedHarm := *harmful
	actual := 0.0
	if observedHarm {
		actual = 1
	}
	adaptiveError := forecast.Adaptive.Risk - actual
	interactionError := forecast.Interaction.Risk - actual
	scores.Observed++
	// Round the products before addition, even on targets that can fuse them.
	scores.AdaptiveSquaredError += float64(adaptiveError * adaptiveError)
	scores.InteractionSquaredError += float64(interactionError * interactionError)
	if learn {
		c.adaptive.Witness(values, observedHarm)
		c.interaction.Witness(values, observedHarm)
	}
	return forecast, nil
}

// Scores returns separate snapshots for learning and holdout rows. A nil or
// uninitialized comparison has zero scores.
func (c *CueComparison) Scores() (learning, holdout CueScores) {
	if c == nil {
		return CueScores{}, CueScores{}
	}
	return c.learningScores, c.holdoutScores
}

// ResetScores starts a new scoring segment without resetting either model.
// It has no effect on a nil or uninitialized comparison.
func (c *CueComparison) ResetScores() {
	if c == nil {
		return
	}
	c.learningScores = CueScores{}
	c.holdoutScores = CueScores{}
}
