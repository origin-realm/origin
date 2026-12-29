package entry

import (
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
)

// comparisonObservation is a current reading, separate from the v1 original.
// From is the cut; the compared steps are (From, To]. The choice/outcome
// flags do not expose their raw fields; public perspectives and amounts
// have their own narrow projections.
type comparisonObservation struct {
	From         int                         `json:"from"`
	To           int                         `json:"to"`
	Choice       *comparisonObservationField `json:"choice,omitempty"`
	Outcome      *comparisonObservationField `json:"outcome,omitempty"`
	StepAmounts  *comparisonStepAmounts      `json:"step_amounts,omitempty"`
	Perspectives []comparisonPerspectiveRow  `json:"perspectives,omitempty"`
	perspectives *comparisonPerspectives
	keys         []string
	research     *comparisonResearchCapture
}

type comparisonObservationField struct {
	Status string `json:"status"`
	At     int    `json:"at,omitempty"`
}

func newComparisonObservation(fields []string, amounts []pack.StepAmount, from, to int) *comparisonObservation {
	if from >= to {
		return nil
	}
	observation := &comparisonObservation{From: from, To: to, StepAmounts: newComparisonStepAmounts(amounts, to-from)}
	choice, outcome := slices.Contains(fields, "choice"), slices.Contains(fields, "outcome")
	if !choice && !outcome {
		if observation.StepAmounts == nil {
			return nil
		}
		return observation
	}
	initial := func(registered bool) *comparisonObservationField {
		if !registered {
			return &comparisonObservationField{Status: "gap", At: from + 1}
		}
		return &comparisonObservationField{Status: "same"}
	}
	observation.Choice, observation.Outcome = initial(choice), initial(outcome)
	if choice {
		observation.keys = append(observation.keys, "choice")
	}
	if outcome {
		observation.keys = append(observation.keys, "outcome")
	}
	return observation
}

func (o *comparisonObservation) step(at int, left, right map[string]any) {
	if o == nil || at <= o.From || at > o.To {
		return
	}
	if o.perspectives != nil {
		o.perspectives.step(at, left, right)
	}
	if len(o.keys) > 0 {
		parent := stepEventDetails(o.keys, left)
		child := stepEventDetails(o.keys, right)
		o.Choice.observe(at, parent["choice"], child["choice"])
		o.Outcome.observe(at, parent["outcome"], child["outcome"])
	}
	if o.StepAmounts != nil {
		o.StepAmounts.step(at, left, right)
	}
	if o.research != nil {
		o.research.step(at, left, right)
	}
}

func (field *comparisonObservationField) observe(at int, left, right any) {
	x, leftOK := left.(string)
	y, rightOK := right.(string)
	field.decide(at, leftOK && rightOK && strings.TrimSpace(x) != "" && strings.TrimSpace(y) != "", x != y)
}

func (field *comparisonObservationField) decide(at int, known, different bool) {
	// The first gap precludes a definite first difference. A later gap
	// cannot invalidate an already observed first difference.
	if field.Status != "same" {
		return
	}
	switch {
	case !known:
		*field = comparisonObservationField{Status: "gap", At: at}
	case different:
		*field = comparisonObservationField{Status: "different", At: at}
	}
}
