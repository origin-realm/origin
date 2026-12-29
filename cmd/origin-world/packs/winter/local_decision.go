//origin:resident

package winter

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func LocalDecisionProgram() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat) {
	world := New()
	seat := GuideLocalSeat(world)
	seat.Binding = "winter-guide/v1"
	return world, timeline.ScopedLaw{}, seat
}

// GuideLocalSeat also adapts the operator's explicitly selected portable
// winter rule. This adapter does not offer deferred binding on its own.
func GuideLocalSeat(w pack.World) pack.LocalDecisionSeat {
	if w.Prompt == nil || w.Parse == nil || !slices.Contains(w.Seats, "guide") {
		return pack.LocalDecisionSeat{}
	}
	explicitDirection := func(_ int, input []byte) pack.LocalReplyEvidence {
		var fields map[string]json.RawMessage
		var direction string
		if json.Unmarshal(input, &fields) != nil || len(fields) != 1 ||
			json.Unmarshal(fields["direction"], &direction) != nil || direction == "" || w.Allows(input) != nil {
			return pack.LocalReplyEvidence{}
		}
		return pack.LocalReplyEvidence{Action: direction}
	}
	return pack.LocalDecisionSeat{
		Question:      winterLocalQuestion(w),
		ReplyEvidence: explicitDirection,
		Prior: func(step int, input []byte) string {
			if direction := explicitDirection(step, input).Action; direction != "" {
				return fmt.Sprintf("Explicit direction %s", direction)
			}
			return ""
		},
	}
}

func winterLocalQuestion(w pack.World) func(int, []byte) (pack.LocalChoice, error) {
	return func(next int, previous []byte) (pack.LocalChoice, error) {
		prompt, err := w.Prompt(next, next, previous)
		if err != nil {
			return pack.LocalChoice{}, err
		}
		public := struct {
			Prompt string `json:"prompt"`
		}{prompt}
		return pack.LocalChoice{Question: public, Record: func(reply []byte) ([]byte, error) {
			moves, err := w.Parse(next, next, string(reply))
			if err != nil || len(moves) != 1 {
				return nil, pack.InvalidLocalReply("The winter guide seat accepts only one direction tagged with the current step number")
			}
			return moves[0], nil
		}}, nil
	}
}
