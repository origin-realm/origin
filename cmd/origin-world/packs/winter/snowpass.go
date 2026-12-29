package winter

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

const (
	ID       = "snowpass"
	Name     = "Crossing the Snow Pass"
	StartDay = 120

	presetVersion = "snowpass-v1"
)

var (
	start = [2]int{11, 8}
	goal  = [2]int{24, 55}

	// This order breaks equal-cost ties independently of Go map iteration.
	snowpassMoves = [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW", "Z"}
)

var loadGame = sync.OnceValues(func() (*game, error) {
	g := &game{Costs: make([]int, 0, Steps*Rows*Cols)}
	for step := 1; step <= Steps; step++ {
		for row := 0; row < Rows; row++ {
			for col := 0; col < Cols; col++ {
				g.Costs = append(g.Costs, snowpassCost(step, row, col))
			}
		}
	}
	route, err := g.planSnowpass()
	if err != nil {
		return nil, err
	}
	g.route = route

	// Canonical input description also pins map geometry, clock and scoring
	// parameters. The second digest covers each default action in order.
	costInput := struct {
		Steps, Rows, Cols, Days, StartDay                          int
		Start, Goal                                                [2]int
		People, LossPerPerson, ScoreDistanceBase, ScorePerDistance int
		StrandedScore                                              int
		WrapColumns                                                bool
		Costs                                                      []int
	}{
		Steps: Steps, Rows: Rows, Cols: Cols, Days: Days, StartDay: StartDay,
		Start: start, Goal: goal, People: startingPeople, LossPerPerson: lossPerPerson,
		ScoreDistanceBase: scoreDistanceBase, ScorePerDistance: scorePerDistance,
		StrandedScore: floor, WrapColumns: true, Costs: g.Costs,
	}
	costBytes, err := json.Marshal(costInput)
	if err != nil {
		return nil, err
	}
	g.pin = fmt.Sprintf("%s/%s/cost:%x/route:%x", presetVersion, winterPlayVersion,
		sha256.Sum256(costBytes), sha256.Sum256([]byte(strings.Join(route, " "))))
	return g, nil
})

// snowpassCost models an invented ridge with passes and a moving cold front.
// All arithmetic is integer and wraps at the same meridian as the world law.
func snowpassCost(step, row, col int) int {
	ridgeColumn := wrap(col + 5)
	ridgeRow := 14 + (ridgeColumn%18)/6
	if abs(row-ridgeRow) <= 1 && ridgeColumn%12 >= 3 {
		return -1
	}
	front := wrap(col - 2*step + 5*(row/3))
	if front < 3 && (row+step/6)%7 == 0 {
		return -1
	}
	cold := max(0, 19-min(front, Cols-front))
	return 10 + 2*abs(row-19) + 2*((row+col)%5) + cold
}

// planSnowpass works backward from the goal at step Steps. Each cell records
// the cheapest open destination plus its continuation. A blocked move with a
// safe fallback would be equivalent to Z, so it cannot improve the plan.
func (g *game) planSnowpass() ([]string, error) {
	const unreachable = 1 << 30
	const cells = Rows * Cols
	var deltas [len(snowpassMoves)][2]int
	for i, move := range snowpassMoves {
		deltas[i] = directions[move]
	}
	next, current := make([]int, cells), make([]int, cells)
	for i := range next {
		next[i] = unreachable
	}
	next[goal[0]*Cols+goal[1]] = 0
	choices := make([]uint8, Steps*cells)

	for step := Steps; step >= 1; step-- {
		for row := 0; row < Rows; row++ {
			for col := 0; col < Cols; col++ {
				cell := row*Cols + col
				current[cell] = unreachable
				for i, delta := range deltas {
					toRow, toCol := row+delta[0], wrap(col+delta[1])
					cost := g.cost(step, toRow, toCol)
					if cost < 0 {
						continue
					}
					total := cost + next[toRow*Cols+toCol]
					if total < current[cell] {
						current[cell] = total
						choices[(step-1)*cells+cell] = uint8(i)
					}
				}
			}
		}
		current, next = next, current
	}
	if next[start[0]*Cols+start[1]] >= startingPeople*lossPerPerson {
		return nil, fmt.Errorf("%s: no surviving route finishes at the goal", ID)
	}

	route := make([]string, Steps)
	row, col := start[0], start[1]
	for step := range route {
		cell := row*Cols + col
		choice := choices[step*cells+cell]
		route[step] = snowpassMoves[choice]
		delta := deltas[choice]
		row, col = row+delta[0], wrap(col+delta[1])
	}
	return route, nil
}
