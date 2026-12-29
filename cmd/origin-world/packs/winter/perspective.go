package winter

import (
	"fmt"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/perspective"
)

func guidePerspective(g *game, s State) perspective.Frame {
	guide := perspective.Actor{
		ID: "guide", Label: "guide", Scope: perspective.Seat, Seen: []perspective.Observation{},
		Active: s.Step < Steps && s.StrandedAt == 0,
	}
	if guide.Active {
		guide.Seen = []perspective.Observation{
			{Label: "Current date", Value: s.Day, Unit: "day"},
			{Label: "Party size", Value: s.Alive, Unit: "person"},
			{Label: "Cumulative loss", Value: s.Loss},
			{Label: "Target coordinates", Value: fmt.Sprintf("%d row · %d column", goal[0], goal[1])},
		}
		row, col := guideCenter(s.Row, s.Col)
		origin, values := g.guideWindow(s.Step+1, row, col)
		moves := make([]perspective.Move, 0, len(directions))
		for _, value := range []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW", "Z"} {
			delta := directions[value]
			moves = append(moves, perspective.Move{Value: value, DR: delta[0], DC: delta[1]})
		}
		target := goal
		guide.Field = &perspective.Field{
			Rows: guideWidth, Cols: guideWidth, Values: values, Origin: origin, Here: [2]int{s.Row, s.Col},
			Target: &target, Wrap: Cols, Control: "direction", Moves: moves, Unit: guideLossUnit,
		}
	}
	if s.Step > 0 && s.Direction != "" {
		action := perspective.Action{Label: s.Direction, At: s.Step}
		switch {
		case s.StrandedAt == s.Step:
			action.Result = "Both cells blocked · party trapped"
		case s.Blocked && s.StepLoss != nil:
			action.Result = fmt.Sprintf("Blocked, stayed in place · loss %d", *s.StepLoss)
		case s.StepLoss != nil:
			action.Result = fmt.Sprintf("Loss %d", *s.StepLoss)
		}
		guide.Action = &action
	}
	return perspective.Frame{At: s.Step, Actors: []perspective.Actor{guide}}
}
