package winter

import "strings"

// SightingRuleNotes explains the recognized physical rule, not any claim
// about the traveller's carry-over loss, numbers, safety or reachability.
type SightingRuleNotes struct {
	DaysPerStep   int    `json:"days_per_step"`
	LossPerPerson int    `json:"loss_per_person"`
	MapUnit       string `json:"map_unit"`
	BothBarred    string `json:"both_barred"`
	Forecast      string `json:"forecast"`
	Independence  string `json:"independence"`
}

func RecognizeSightingRule(pin string) *SightingRuleNotes {
	tables, known := strings.CutPrefix(pin, presetVersion+"/"+winterPlayVersion+"/cost:")
	if !known {
		return nil
	}
	cost, route, ok := strings.Cut(tables, "/route:")
	if !ok || !lowerHexDigest(cost) || !lowerHexDigest(route) {
		return nil
	}
	return &SightingRuleNotes{
		DaysPerStep:   Days,
		LossPerPerson: lossPerPerson,
		MapUnit:       guideLossUnit,
		BothBarred:    "If both the desired cell and the current cell are blocked, the party is trapped; do not treat -1 as a loss or infer it by ordinary subtraction.",
		Forecast:      "The map is a loss forecast for the next physical step; it does not mean loss has already been charged, that the cell is reachable, or that a safe route exists. Post-step evidence records only the cell actually occupied and that step's loss.",
		Independence:  "Map values for the same loss table, physical step, and cell are not independent winter conditions; if they also share the original history prefix, they are the same observation.",
	}
}

func lowerHexDigest(text string) bool {
	return len(text) == 64 && strings.IndexFunc(text, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
	}) < 0
}

// A map fact describes only the frozen record, independent of the question.
type SightingCellFact string

const (
	SightingCellUnrecorded SightingCellFact = "unrecorded"
	SightingCellNoMap      SightingCellFact = "no_map"
	SightingCellOffMap     SightingCellFact = "off_map"
	SightingCellBarred     SightingCellFact = "barred"
	SightingCellVisible    SightingCellFact = "visible"
)

// The filter describes the first reason a tick cannot contribute to this
// query. The raw fact remains available even outside the query interval.
type SightingCellFilter string

const (
	SightingOutsideWindow SightingCellFilter = "outside_window"
	SightingNoObservation SightingCellFilter = "no_observation"
	SightingVisited       SightingCellFilter = "visited"
	SightingThreshold     SightingCellFilter = "threshold"
	SightingWrongKind     SightingCellFilter = "wrong_kind"
	SightingTooShort      SightingCellFilter = "insufficient_span"
	SightingMatched       SightingCellFilter = "matched"
)

type SightingCellStep struct {
	ForStep int                `json:"for_step"`
	MapAt   int                `json:"map_at"`
	Fact    SightingCellFact   `json:"fact"`
	Loss    *int               `json:"loss,omitempty"`
	Filter  SightingCellFilter `json:"filter"`
}

func (cell SightingCell) Valid() bool {
	return cell.Row >= 0 && cell.Row < Rows && cell.Col >= 0 && cell.Col < Cols
}

// ExplainSightingCell uses the same admission and completed intervals as
// SearchSightingFrames. It never reloads a world or fills an absent map.
func ExplainSightingCell(frames []SightingFrame, q SightingQuery, cell SightingCell, spans []SightingSpan) ([]int, []SightingCellStep) {
	standingAt := []int{}
	for _, frame := range frames {
		if frame.SightingCell == cell {
			standingAt = append(standingAt, frame.At)
		}
	}
	var matched [Steps]bool
	for _, span := range spans {
		if span.SightingCell == cell {
			for _, sample := range span.Observations {
				matched[sample.ForStep-1] = true
			}
		}
	}
	steps := make([]SightingCellStep, Steps)
	for at := range steps {
		fact, loss := sightingCellFact(frames, at, cell)
		step := SightingCellStep{ForStep: at + 1, MapAt: at, Fact: fact, Loss: loss}
		switch {
		case at+1 < q.From || at+1 > q.To:
			step.Filter = SightingOutsideWindow
		case loss == nil:
			step.Filter = SightingNoObservation
		case matched[at]:
			step.Filter = SightingMatched
		default:
			step.Filter = q.cellExclusion(*loss, len(standingAt) != 0)
			if step.Filter == "" {
				step.Filter = SightingTooShort
			}
		}
		steps[at] = step
	}
	return standingAt, steps
}

func sightingCellFact(frames []SightingFrame, at int, cell SightingCell) (SightingCellFact, *int) {
	if at >= len(frames) {
		return SightingCellUnrecorded, nil
	}
	field := frames[at].Map
	if field == nil {
		return SightingCellNoMap, nil
	}
	row := cell.Row - field.Origin[0]
	col := wrap(cell.Col - field.Origin[1])
	if row < 0 || row >= field.Rows || col >= field.Cols {
		return SightingCellOffMap, nil
	}
	loss := field.Values[row*field.Cols+col]
	if loss == -1 {
		return SightingCellBarred, &loss
	}
	return SightingCellVisible, &loss
}

func (q SightingQuery) cellExclusion(loss int, visited bool) SightingCellFilter {
	if visited {
		return SightingVisited
	}
	if (loss == -1) != q.Barred {
		return SightingWrongKind
	}
	if !q.Barred && (loss < q.MinLoss || (q.MaxLoss != nil && loss > *q.MaxLoss)) {
		return SightingThreshold
	}
	return ""
}
