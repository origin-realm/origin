// Package winter hosts a 60-step journey through a synthetic winter.
package winter

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/origin-realm/origin/worldpack/pack"
)

const (
	Steps = 60
	Rows  = 36
	Cols  = 72
	Days  = 5

	floor             = -1_000_000
	winterPlayVersion = "play-v1"
	startingPeople    = 30
	lossPerPerson     = 110
	scoreDistanceBase = 37
	scorePerDistance  = 3300
	guideLossUnit     = "loss"
)

var directions = map[string][2]int{
	"N": {1, 0}, "S": {-1, 0}, "E": {0, 1}, "W": {0, -1},
	"NE": {1, 1}, "NW": {1, -1}, "SE": {-1, 1}, "SW": {-1, -1}, "Z": {0, 0},
}

type game struct {
	Costs []int
	route []string
	pin   string
}

// State is the winter rule's replayable state after the numbered physical step.
// StrandedAt is the one-based step whose desired and fallback cells were both
// barred; subsequent physical steps advance the clock but do not move anyone.
type State struct {
	Step       int     `json:"step"`
	Day        int     `json:"day"`
	Row        int     `json:"row"`
	Col        int     `json:"col"`
	Loss       int     `json:"loss"`
	Alive      int     `json:"alive"`
	Distance   int     `json:"distance"`
	Score      int     `json:"score"`
	Direction  string  `json:"direction,omitempty"`
	Wanted     *[2]int `json:"wanted,omitempty"`
	Blocked    bool    `json:"blocked"`
	StepLoss   *int    `json:"step_loss,omitempty"`
	StrandedAt int     `json:"stranded_at,omitempty"`

	Overrides map[int]string `json:"overrides,omitempty"`
	Rule      string         `json:"rule"`
}

// New describes this world to the shared command and HTTP layer.
func New() pack.World {
	return pack.World{
		ID: ID, Name: Name, Steps: Steps, StepUnit: "five days",
		Controls: []pack.Control{
			{Key: "direction", Name: "Next-step direction", Unit: "direction", Type: "string",
				Choices: []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW", "Z"},
				Note:    "Branch from a completed step, replacing only the immediately following action. Action 10 branches from step 9. Z means stay in place."},
			{Key: "route", Name: "Remaining route", Unit: "direction sequence", Type: "string", Min: 1, Max: Steps,
				Note: "Separate directions with spaces and provide exactly all actions from the branch point through step 60."},
		},
		Metrics: []pack.Metric{
			{Key: "alive", Name: "Survivors", Unit: "person"},
			{Key: "distance", Name: "Distance to the snow pass", Unit: "point"},
			{Key: "score", Name: "Score", Unit: "branch"},
		},
		Initial: initial, Advance: advance, Change: change, StepIntent: stepIntent, BorrowInput: directionInput,
		ReplacementOptions: replacementOptions,
		EventFields:        []string{"direction", "blocked", "step_loss", "row", "col"},
		View:               view, Seats: []string{"guide"}, Prompt: prompt, Parse: parseReply, Schema: guideSchema,
	}
}

func initial() ([]byte, error) {
	g, err := loadGame()
	if err != nil {
		return nil, err
	}
	s := State{Day: StartDay, Row: start[0], Col: start[1], Rule: g.pin}
	s.measure()
	return json.Marshal(s)
}

func readState(raw []byte) (*game, State, error) {
	g, err := loadGame()
	var s State
	if err != nil {
		return nil, s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, s, fmt.Errorf("winter: invalid saved state: %w", err)
	}
	if s.Rule != g.pin || s.Step < 0 || s.Step > Steps ||
		s.Day != StartDay+Days*s.Step || s.Row < 0 || s.Row >= Rows ||
		s.Col < 0 || s.Col >= Cols || s.Loss < 0 || s.StrandedAt < 0 ||
		s.StrandedAt > s.Step {
		return nil, s, fmt.Errorf("winter: state does not match the pinned game or its step")
	}
	for step, dir := range s.Overrides {
		if step <= s.Step || step > Steps {
			return nil, s, fmt.Errorf("winter: saved override step %d is outside the remaining route", step)
		}
		if _, ok := directions[dir]; !ok {
			return nil, s, fmt.Errorf("winter: saved override direction at step %d is not legal", step)
		}
	}
	return g, s, nil
}

func view(raw []byte) (map[string]any, error) {
	g, s, err := readState(raw)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	delete(result, "overrides")
	result["perspective"] = guidePerspective(g, s)
	return result, nil
}

func (g *game) cost(step, row, col int) int {
	if row < 0 || row >= Rows {
		return -1
	}
	return g.Costs[((step-1)*Rows+row)*Cols+col]
}

func wrap(col int) int { return (col%Cols + Cols) % Cols }

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func (s *State) measure() {
	col := abs(s.Col - goal[1])
	s.Distance = max(abs(s.Row-goal[0]), min(col, Cols-col))
	s.Alive = max(0, startingPeople-s.Loss/lossPerPerson)
	switch {
	case s.StrandedAt != 0:
		s.Alive, s.Score = 0, floor
	case s.Alive == 0:
		s.Score = -s.Loss
	default:
		s.Score = (scoreDistanceBase-s.Distance)*scorePerDistance - s.Loss
	}
}

func advance(step int, prev, input []byte) ([]byte, error) {
	g, s, err := readState(prev)
	if err != nil {
		return nil, err
	}
	intent, err := g.directionAt(step, s, input)
	if err != nil {
		return nil, err
	}
	delete(s.Overrides, step)
	s.Step, s.Day = step, StartDay+step*Days
	s.Direction, s.Wanted, s.StepLoss, s.Blocked = "", nil, nil, false
	if intent.Identity != "" {
		delta := directions[intent.Identity]
		row, col := s.Row+delta[0], wrap(s.Col+delta[1])
		s.Direction, s.Wanted = intent.Identity, &[2]int{row, col}
		cost := g.cost(step, row, col)
		if cost < 0 {
			s.Blocked = true
			cost = g.cost(step, s.Row, s.Col)
		} else {
			s.Row, s.Col = row, col
		}
		if cost < 0 {
			s.StrandedAt = step
		} else {
			s.Loss += cost
			s.StepLoss = &cost
		}
	}
	s.measure()
	return json.Marshal(s)
}

func stepIntent(step int, previous, input []byte) (pack.StepIntent, error) {
	g, s, err := readState(previous)
	if err != nil {
		return pack.StepIntent{}, err
	}
	return g.directionAt(step, s, input)
}

func (g *game) directionAt(step int, s State, input []byte) (pack.StepIntent, error) {
	if step != s.Step+1 || step > Steps {
		return pack.StepIntent{}, fmt.Errorf("winter: step %d does not follow saved step %d", step, s.Step)
	}
	command, err := readAction(input, false)
	if err != nil || s.StrandedAt != 0 {
		return pack.StepIntent{}, err
	}
	if command.direction != "" {
		return pack.StepIntent{Identity: command.direction, Explicit: true}, nil
	}
	if direction := s.Overrides[step]; direction != "" {
		return pack.StepIntent{Identity: direction, FromOverride: true}, nil
	}
	return pack.StepIntent{Identity: g.route[step-1]}, nil
}

func directionInput(identity string) ([]byte, error) {
	if _, valid := directions[identity]; !valid {
		return nil, fmt.Errorf("winter: invalid direction %q", identity)
	}
	return json.Marshal(struct {
		Direction string `json:"direction"`
	}{identity})
}

func replacementOptions(_ int, _ []byte) ([]pack.ReplacementOption, error) {
	options := make([]pack.ReplacementOption, 0, len(directions))
	for _, direction := range slices.Sorted(maps.Keys(directions)) {
		raw, err := directionInput(direction)
		if err != nil {
			return nil, err
		}
		option := pack.ReplacementOption{ID: direction, Input: raw}
		if direction == "Z" {
			option.Description = "Stay in place"
		}
		options = append(options, option)
	}
	return options, nil
}

type action struct {
	direction string
	route     string
}

func readAction(raw []byte, allowRoute bool) (action, error) {
	var a action
	var fields map[string]json.RawMessage
	if len(raw) == 0 {
		return a, nil // A missing optional input has the same meaning as {}.
	}
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return a, fmt.Errorf("winter: expected a JSON object with direction or an empty {}")
	}
	for key, value := range fields {
		switch {
		case key == "direction":
			if err := json.Unmarshal(value, &a.direction); err != nil {
				return a, fmt.Errorf("winter: direction must be a named string")
			}
			if _, valid := directions[a.direction]; !valid {
				return a, fmt.Errorf("winter: direction must be N, NE, E, SE, S, SW, W, NW or Z")
			}
		case key == "route" && allowRoute:
			if err := json.Unmarshal(value, &a.route); err != nil || a.route == "" {
				return a, fmt.Errorf("winter: route must be a nonempty string of directions")
			}
		default:
			return a, fmt.Errorf("winter: unknown field %q; use direction or, when forking, route", key)
		}
	}
	if a.direction != "" && a.route != "" {
		return a, fmt.Errorf("winter: choose direction or route, not both")
	}
	return a, nil
}

func change(at int, prev, raw []byte) ([]byte, error) {
	g, s, err := readState(prev)
	if err != nil {
		return nil, err
	}
	if at != s.Step {
		return nil, fmt.Errorf("winter: change at step %d does not match state step %d", at, s.Step)
	}
	command, err := readAction(raw, true)
	if err != nil {
		return nil, err
	}
	if command == (action{}) {
		return prev, nil
	}
	if at == Steps || s.StrandedAt != 0 {
		return nil, fmt.Errorf("winter: cannot change directions after the route ended; fork an earlier step")
	}
	set := func(step int, dir string) {
		if dir == g.route[step-1] {
			delete(s.Overrides, step)
			return
		}
		if s.Overrides == nil {
			s.Overrides = make(map[int]string)
		}
		s.Overrides[step] = dir
	}
	if command.direction != "" {
		set(at+1, command.direction)
	} else {
		moves, err := parseMoves(command.route, Steps-at)
		if err != nil {
			return nil, err
		}
		for i, dir := range moves {
			set(at+1+i, dir)
		}
	}
	return json.Marshal(s)
}
