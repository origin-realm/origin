package winter

import (
	"encoding/json"
	"fmt"
	"strings"
)

func parseMoves(raw string, count int) ([]string, error) {
	if len(raw) > 4*count+2 {
		return nil, fmt.Errorf("winter: return only %d space-separated directions", count)
	}
	moves := strings.Fields(raw)
	if len(moves) != count {
		return nil, fmt.Errorf("winter: expected exactly %d directions, got %d", count, len(moves))
	}
	for i, dir := range moves {
		if _, ok := directions[dir]; !ok {
			return nil, fmt.Errorf("winter: item %d is not a direction (use N, NE, E, SE, S, SW, W, NW or Z)", i+1)
		}
	}
	return moves, nil
}

// prompt presents the current party and a time-indexed corridor of legal game
// observations, not the preset route or any prior proposal.
func prompt(step, until int, prev []byte) (string, error) {
	g, s, err := readState(prev)
	if err != nil {
		return "", err
	}
	if step != s.Step+1 || until < step || until > Steps {
		return "", fmt.Errorf("winter: invalid guide interval %d..%d after saved step %d", step, until, s.Step)
	}
	if s.StrandedAt != 0 {
		return "", fmt.Errorf("winter: nobody can leave after stranding at step %d; fork an earlier step", s.StrandedAt)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SNOWPASS v1: guide seat, five days per move. Starting at row %d column %d on day %d. The party has %d people left after %d loss; goal row %d column %d.\n",
		s.Row, s.Col, s.Day, s.Alive, s.Loss, goal[0], goal[1])
	fmt.Fprintf(&b, "Return exactly %d moves for physical steps %d through %d, as a single JSON object keyed by each decimal step number (e.g. {\"10\":\"E\",\"11\":\"NE\"}). No prose. Use N, NE, E, SE, S, SW, W, NW, Z. N=row+1, E=column+1, Z=stay; rows 0..35, columns wrap mod 72.\n",
		until-step+1, step, until)
	b.WriteString("A move charges the listed five-day loss at the destination. -1 means barred: pay the loss at your old cell instead. If it too is barred the party is stranded. Every 110 cumulative loss costs one person. Prefer plans that survive; then get as close as possible to goal and minimize loss. No prior route is supplied.\n")
	b.WriteString("Cost table: 'step firstRow firstCol: row/row/...' (9 rows × 9 columns per step, comma-separated increasing indices; wrap columns). Outside the table is unknown.\n")
	row, col := s.Row, s.Col
	for physical := step; physical <= until; physical++ {
		row, col = guideCenter(row, col)
		origin, values := g.guideWindow(physical, row, col)
		fmt.Fprintf(&b, "%d %d %d: ", physical, origin[0], origin[1])
		for r := 0; r < guideWidth; r++ {
			if r != 0 {
				b.WriteByte('/')
			}
			for c := 0; c < guideWidth; c++ {
				if c != 0 {
					b.WriteByte(',')
				}
				fmt.Fprintf(&b, "%d", values[r*guideWidth+c])
			}
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

const guideWidth = 9

func guideCenter(row, col int) (int, int) {
	return row + sign(goal[0]-row), wrap(col + sign((goal[1]-col+Cols+Cols/2)%Cols-Cols/2))
}

// guideWindow is the exact bounded observation shared by the prompt and the
// guide view. Its first row and column are the first indices in the table.
func (g *game) guideWindow(step, row, col int) ([2]int, []int) {
	origin := [2]int{row - guideWidth/2, wrap(col - guideWidth/2)}
	values := make([]int, 0, guideWidth*guideWidth)
	for r := 0; r < guideWidth; r++ {
		for c := 0; c < guideWidth; c++ {
			values = append(values, g.cost(step, origin[0]+r, wrap(origin[1]+c)))
		}
	}
	return origin, values
}

func sign(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	default:
		return 0
	}
}

func parseReply(step, until int, reply string) ([][]byte, error) {
	if step < 1 || until < step || until > Steps {
		return nil, fmt.Errorf("winter: guide interval %d..%d is invalid", step, until)
	}
	if strings.HasPrefix(strings.TrimSpace(reply), "{") {
		d := json.NewDecoder(strings.NewReader(reply))
		if _, err := d.Token(); err != nil {
			return nil, fmt.Errorf("winter: incomplete numbered route")
		}
		numbered := map[string]string{}
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			var dir string
			if _, duplicate := numbered[key]; err != nil || !ok || duplicate || d.Decode(&dir) != nil {
				return nil, fmt.Errorf("winter: repeated or invalid step")
			}
			if _, ok := directions[dir]; !ok {
				return nil, fmt.Errorf("winter: invalid direction")
			}
			numbered[key] = dir
		}
		if _, err := d.Token(); err != nil || !json.Valid([]byte(reply)) || len(numbered) != until-step+1 {
			return nil, fmt.Errorf("winter: incomplete numbered route")
		}
		parts := []string{}
		for i := step; i <= until; i++ {
			dir, ok := numbered[fmt.Sprint(i)]
			if !ok {
				return nil, fmt.Errorf("winter: missing direction at %d", i)
			}
			parts = append(parts, dir)
		}
		reply = strings.Join(parts, " ")
	}
	moves, err := parseMoves(reply, until-step+1)
	if err != nil {
		return nil, err
	}
	inputs := make([][]byte, len(moves))
	for i, dir := range moves {
		// dir is a validated enum; no raw response text enters the law.
		inputs[i], _ = json.Marshal(struct {
			Direction string `json:"direction"`
		}{Direction: dir})
	}
	return inputs, nil
}

// The local subscription supports a typed response, not just a text hint.
// Require precisely the remaining moves so no guessed suffix is needed.
func guideSchema(step, until int) []byte {
	props := map[string]any{}
	keys := []string{}
	for n := step; n <= until; n++ {
		key := fmt.Sprint(n)
		keys = append(keys, key)
		props[key] = map[string]any{"type": "string", "enum": []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW", "Z"}}
	}
	raw, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": keys, "additionalProperties": false})
	return raw
}
