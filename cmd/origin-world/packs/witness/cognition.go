package witness

import (
	"math/bits"
	"slices"

	"github.com/origin-realm/origin/nous/memory"
)

const priorEffectReading = "prior-effect"

type advice struct {
	Risk     float64 `json:"risk"`
	Harmful  bool    `json:"harmful"`
	Decisive bool    `json:"decisive"`
	Probe    bool    `json:"probe"`
}

type cognition struct {
	Advice               *advice      `json:"advice,omitempty"`
	Recent               []experience `json:"recent,omitempty"`
	Conflict             []experience `json:"conflict,omitempty"`
	OtherConflict        []experience `json:"other_conflict,omitempty"`
	WitnessConflict      []experience `json:"witness_conflict,omitempty"`
	WitnessOtherConflict []experience `json:"witness_other_conflict,omitempty"`
	WitnessHere          *experience  `json:"witness_here,omitempty"`
	WitnessContrast      *experience  `json:"witness_contrast,omitempty"`
	PriorEffect          *priorEffect `json:"prior_effect,omitempty"`
}

// priorEffect reports what was in the frozen reading, not everything ever
// observed. Seen flags can coexist; in particular, local success and failure
// are a conflict, not a verdict about the next action.
type priorEffect struct {
	PriorSeen  settledOutcomes  `json:"prior_seen"`
	LocalSeen  localOutcomes    `json:"local_seen"`
	Comparison *priorComparison `json:"comparison,omitempty"`
}

type settledOutcomes struct {
	Success bool `json:"success"`
	Failure bool `json:"failure"`
}

type localOutcomes struct {
	NoAction bool `json:"no_action"`
	Unseen   bool `json:"unseen"`
	settledOutcomes
}

type priorComparison struct {
	WithMatchedPrior    localAdvice `json:"with_matched_prior"`
	WithoutMatchedPrior localAdvice `json:"without_matched_prior"`
	DirectionChanged    bool        `json:"direction_changed"`
}

func recall(history []experience, frames frameWindow, reading string) (*cognition, error) {
	if reading == "empty" {
		return nil, nil
	}
	if reading == "contrast" {
		return recallContrast(history, frames), nil
	}
	if reading == priorEffectReading {
		return recallPriorEffect(history, frames)
	}
	all := make([]memory.Experience, 0, len(history))
	witnessed := make([]memory.Experience, 0, len(history))
	for _, e := range history {
		value := toMemory(e)
		all = append(all, value)
		if e.Source == "witness" && value.Harmful != nil {
			witnessed = append(witnessed, value)
		}
	}
	view := new(cognition)
	if reading != "recent" && len(witnessed) > 1 {
		pairs, err := memory.Recall(witnessed, frames)
		if err != nil {
			return nil, err
		}
		view.WitnessConflict = render(pairs.Conflict, nil, "witness")
		view.WitnessOtherConflict = render(pairs.OtherConflict, nil, "witness")
	}
	if reading == "evidence" {
		return view, nil
	}
	read, err := memory.Recall(all, frames)
	if err != nil {
		return nil, err
	}
	view.Recent = render(read.Recent, history, "")
	if reading == "recent" {
		return view, nil
	}
	judge := read.Adaptive
	switch reading {
	case "legacy":
		judge = read.Legacy
	case "interaction":
		learner := memory.NewInteraction()
		for _, e := range all {
			if e.Harmful != nil {
				learner.Witness(flatten(e.Window), *e.Harmful)
			}
		}
		judge = learner.Predict(flatten(frames))
	}
	projection := advice(judge)
	view.Advice = &projection
	view.Conflict = render(read.Conflict, history, "")
	view.OtherConflict = render(read.OtherConflict, history, "")
	return view, nil
}

// recallPriorEffect holds the original adaptive history fixed except for
// removing the exact-window prior outcomes. Other sources and windows still
// participate, so the second reading is not a local-only judgment.
func recallPriorEffect(history []experience, frames frameWindow) (*cognition, error) {
	effect := new(priorEffect)
	all := make([]memory.Experience, 0, len(history))
	without := make([]memory.Experience, 0, len(history))
	for _, e := range history {
		value := toMemory(e)
		all = append(all, value)
		matched := slices.EqualFunc(e.Frames, frames, slices.Equal[[]bool])
		if matched && e.Source == "resident" {
			switch e.Result {
			case "no-action":
				effect.LocalSeen.NoAction = true
			case "unseen":
				effect.LocalSeen.Unseen = true
			case "success":
				effect.LocalSeen.Success = true
			case "failure":
				effect.LocalSeen.Failure = true
			}
		}
		if matched && e.Source == "prior" && value.Harmful != nil {
			if *value.Harmful {
				effect.PriorSeen.Failure = true
			} else {
				effect.PriorSeen.Success = true
			}
			continue
		}
		without = append(without, value)
	}
	if effect.PriorSeen.Success || effect.PriorSeen.Failure {
		withRead, err := memory.Recall(all, frames)
		if err != nil {
			return nil, err
		}
		withoutRead, err := memory.Recall(without, frames)
		if err != nil {
			return nil, err
		}
		withAdvice, withoutAdvice := withRead.Adaptive, withoutRead.Adaptive
		effect.Comparison = &priorComparison{
			WithMatchedPrior:    localAdvice{Harmful: withAdvice.Harmful, Decisive: withAdvice.Decisive},
			WithoutMatchedPrior: localAdvice{Harmful: withoutAdvice.Harmful, Decisive: withoutAdvice.Decisive},
			DirectionChanged:    withAdvice.Harmful != withoutAdvice.Harmful,
		}
	}
	return &cognition{PriorEffect: effect}, nil
}

// recallContrast spends at most two slots on external results. A conflict
// here is more relevant than a neighboring comparison; a conflicted neighbor
// is never a stable opposite, regardless of its last result.
func recallContrast(history []experience, frames frameWindow) *cognition {
	type outcomes struct{ success, failure int } // one-based history positions
	hereKey := windowBits(frames)
	windows := make(map[uint64]outcomes)
	for i, e := range history {
		if e.Source != "witness" || (e.Result != "success" && e.Result != "failure") {
			continue
		}
		key := windowBits(e.Frames)
		at := windows[key]
		if e.Result == "success" {
			at.success = i + 1
		} else {
			at.failure = i + 1
		}
		windows[key] = at
	}

	view := new(cognition)
	here := windows[hereKey]
	latest := max(here.success, here.failure)
	if latest == 0 {
		return view
	}
	if earlier := min(here.success, here.failure); earlier != 0 {
		view.WitnessConflict = []experience{history[earlier-1], history[latest-1]}
		return view
	}
	view.WitnessHere = &history[latest-1]

	neighbor := 0
	for key, pair := range windows {
		if bits.OnesCount64(hereKey^key) != 1 {
			continue
		}
		switch {
		case here.success != 0 && pair.success == 0:
			neighbor = max(neighbor, pair.failure)
		case here.failure != 0 && pair.failure == 0:
			neighbor = max(neighbor, pair.success)
		}
	}
	if neighbor != 0 {
		view.WitnessContrast = &history[neighbor-1]
	}
	return view
}

// A book fixes the matrix shape, and a valid window has at most 45 cells.
// Packing rows in order preserves equality and the number of differing cells.
func windowBits(frames frameWindow) uint64 {
	var key uint64
	for _, row := range frames {
		for _, on := range row {
			key <<= 1
			if on {
				key |= 1
			}
		}
	}
	return key
}

func toMemory(e experience) memory.Experience {
	value := memory.Experience{Window: e.Frames}
	if e.Result == "success" || e.Result == "failure" {
		harmful := e.Result == "failure"
		value.Harmful = &harmful
	}
	return value
}

func flatten(frames [][]bool) []bool {
	bits := make([]bool, 0, len(frames)*len(frames[0]))
	for _, frame := range frames {
		bits = append(bits, frame...)
	}
	return bits
}

func render(records []memory.Experience, history []experience, source string) []experience {
	var visible []experience
	for _, record := range records {
		if record.Harmful == nil {
			continue
		}
		e := experience{Frames: record.Window, Result: "success", Source: source}
		if *record.Harmful {
			e.Result = "failure"
		}
		if e.Source == "" {
			e.Source = evidenceSource(e, history)
		}
		visible = append(visible, e)
	}
	return visible
}

// Recall's evidence contains the observed window and verdict, not an
// occurrence ID. Say "mixed" rather than misattribute a matching observation
// that the resident and another witness both supplied.
func evidenceSource(e experience, history []experience) string {
	source := ""
	for _, historical := range history {
		if historical.Result != e.Result || !slices.EqualFunc(historical.Frames, e.Frames, slices.Equal[[]bool]) {
			continue
		}
		if source != "" && source != historical.Source {
			return "mixed"
		}
		source = historical.Source
	}
	return source
}
