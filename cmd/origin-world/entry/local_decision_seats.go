package entry

import (
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type localQuestion struct {
	public any
	input  func([]byte) ([]byte, error)
}

func localUnconfirmedDecision(step int) error {
	return fmt.Errorf("Could not confirm the choice at step %d; use show --at %d to check the original ledger", step, step)
}

// Only classify a verified, explicit input at the exact target step. A state
// value (for example winter's default direction) is not evidence of a choice.
func recordedLocalChoice(seat pack.LocalDecisionSeat, h timeline.History, step int) string {
	if seat.Prior == nil || step >= len(h.States) {
		return ""
	}
	for _, event := range h.Events {
		if event.Kind == "step" && event.Step == step {
			if object(event.Payload) == nil {
				return seat.Prior(step, event.Payload)
			}
			break
		}
	}
	return ""
}

func localPriorDecision(seat pack.LocalDecisionSeat, h timeline.History, step int) error {
	if choice := recordedLocalChoice(seat, h, step); choice != "" {
		return fmt.Errorf("Step %d already has %s; it was not written by this operation", step, choice)
	}
	return localUnconfirmedDecision(step)
}
