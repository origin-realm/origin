package winter

import "fmt"

// SightingQuery bounds the destination step, not the map's observation step.
// At the end of physical step s the guide's map covers physical step s+1.
type SightingQuery struct {
	From    int  `json:"from"`
	To      int  `json:"to"`
	MinSpan int  `json:"min_span"`
	MinLoss int  `json:"min_loss"`
	MaxLoss *int `json:"max_loss,omitempty"`
	Barred  bool `json:"barred"`
}

func (q SightingQuery) Validate() error {
	if q.From < 1 || q.To > Steps || q.From > q.To {
		return fmt.Errorf("Physical step must be in the inclusive range 1..%d", Steps)
	}
	if q.MinSpan < 1 || q.MinSpan > Steps {
		return fmt.Errorf("Consecutive step count must be 1..%d", Steps)
	}
	if q.Barred && (q.MinLoss != 0 || q.MaxLoss != nil) {
		return fmt.Errorf("Blocked-cell queries do not use loss bounds")
	}
	if q.MinLoss < 0 || (q.MaxLoss != nil && *q.MaxLoss < q.MinLoss) {
		return fmt.Errorf("Loss range must satisfy 0 ≤ --min-loss ≤ --max-loss; -1 means disabled")
	}
	return nil
}

type SightingCell struct {
	Row int `json:"row"`
	Col int `json:"col"`
}

// SightingMap contains only the exact window shown to the guide at one
// committed boundary. Origin may include barred rows outside the board.
type SightingMap struct {
	Rows   int    `json:"rows"`
	Cols   int    `json:"cols"`
	Origin [2]int `json:"origin"`
	Wrap   int    `json:"wrap_columns"`
	Unit   string `json:"unit"`
	Values []int  `json:"values"`
}

type SightingFrame struct {
	At int `json:"at"`
	SightingCell
	StepLoss *int         `json:"step_loss,omitempty"`
	Map      *SightingMap `json:"map"`
}

type MapSighting struct {
	ObservedAt int `json:"observed_at"`
	ForStep    int `json:"for_step"`
	Loss       int `json:"loss"`
}

type SightingSpan struct {
	SightingCell
	Observations []MapSighting
}

// ProjectSightingFrames strips inputs, requested directions, and engine state.
// The same visible figure as the live guide is the sole source of map values.
func ProjectSightingFrames(states [][]byte) (string, []SightingFrame, error) {
	if len(states) == 0 {
		return "", nil, fmt.Errorf("winter: missing verified genesis")
	}
	var rule string
	frames := make([]SightingFrame, len(states))
	for step, raw := range states {
		g, state, err := readState(raw)
		if err != nil {
			return "", nil, err
		}
		if state.Step != step {
			return "", nil, fmt.Errorf("winter: expected physical state step %d, got %d", step, state.Step)
		}
		rule = state.Rule
		frames[step] = projectSightingFrame(g, state)
	}
	return rule, frames, nil
}

func projectSightingFrame(g *game, state State) SightingFrame {
	frame := SightingFrame{At: state.Step, SightingCell: SightingCell{state.Row, state.Col}, StepLoss: state.StepLoss}
	if field := guidePerspective(g, state).Actors[0].Field; field != nil {
		frame.Map = &SightingMap{
			Rows: field.Rows, Cols: field.Cols, Origin: field.Origin, Wrap: field.Wrap, Unit: field.Unit, Values: field.Values,
		}
	}
	return frame
}

// ValidateSightingFrames checks the detached representation without loading
// the installed weather table or attempting to fill any missing view.
func ValidateSightingFrames(frames []SightingFrame) error {
	if len(frames) == 0 || len(frames) > Steps+1 {
		return fmt.Errorf("winter: invalid number of physical observation frames")
	}
	for at, f := range frames {
		if f.At != at || f.Row < 0 || f.Row >= Rows || f.Col < 0 || f.Col >= Cols ||
			(f.StepLoss != nil && (at == 0 || *f.StepLoss < 0)) {
			return fmt.Errorf("winter: invalid observation at physical step %d", at)
		}
		if m := f.Map; m != nil {
			if at == Steps || m.Rows != guideWidth || m.Cols != guideWidth || m.Wrap != Cols || m.Unit != guideLossUnit ||
				m.Origin[0] < -guideWidth/2 || m.Origin[0] >= Rows-guideWidth/2 || m.Origin[1] < 0 || m.Origin[1] >= Cols ||
				len(m.Values) != guideWidth*guideWidth {
				return fmt.Errorf("winter: invalid guide map at physical step %d", at)
			}
			for i, value := range m.Values {
				row := m.Origin[0] + i/m.Cols
				if value < -1 || ((row < 0 || row >= Rows) && value != -1) {
					return fmt.Errorf("winter: invalid guide loss at physical step %d", at)
				}
			}
		}
	}
	return nil
}

// SearchSightingFrames only reads verified or admitted frames. A missing map,
// filtered cell, or skipped tick cannot make a new continuous observation.
func SearchSightingFrames(frames []SightingFrame, q SightingQuery) []SightingSpan {
	var footprints [Rows][Cols]bool
	for _, frame := range frames {
		footprints[frame.Row][frame.Col] = true
	}
	var spans []SightingSpan
	var seen [Rows][Cols][]MapSighting
	for at := q.From - 1; at < q.To && at < len(frames); at++ {
		field := frames[at].Map
		if field == nil {
			continue
		}
		for r := 0; r < field.Rows; r++ {
			row := field.Origin[0] + r
			if row < 0 || row >= Rows {
				continue
			}
			for c := 0; c < field.Cols; c++ {
				col := wrap(field.Origin[1] + c)
				loss := field.Values[r*field.Cols+c]
				if q.cellExclusion(loss, footprints[row][col]) != "" {
					continue
				}
				seen[row][col] = append(seen[row][col], MapSighting{ObservedAt: at, ForStep: at + 1, Loss: loss})
			}
		}
	}
	for row := range seen {
		for col, samples := range seen[row] {
			for begin := 0; begin < len(samples); {
				end := begin + 1
				for end < len(samples) && samples[end].ForStep == samples[end-1].ForStep+1 {
					end++
				}
				if end-begin >= q.MinSpan {
					spans = append(spans, SightingSpan{SightingCell{row, col}, samples[begin:end]})
				}
				begin = end
			}
		}
	}
	return spans
}
