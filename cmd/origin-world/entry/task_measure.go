package entry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/timeline"
)

const MaxTaskMeasureParts = 16

const maxTaskMeasureCodePoints = 256

// TaskMeasurePart names a field inside the task-v1 view, never the enclosing
// state. Path components are string object keys or int array indices.
type TaskMeasurePart struct {
	Step  int     `json:"step"`
	Path  []any   `json:"path"`
	Runes *[2]int `json:"code_points,omitempty"`
}

type TaskMeasurePosition struct {
	TaskMeasurePart
	Position int    `json:"position"`
	Digest   string `json:"digest"`
}

type TaskMeasureSelection struct {
	Positions []TaskMeasurePosition
	Parts     []json.RawMessage
	Receipt   string
}

// MeasureTaskParts reads only the named, already committed native book; it
// neither follows recorded links out of it nor passes journal inputs to callers.
func (e Engine) MeasureTaskParts(ctx context.Context, world, history string, parts []TaskMeasurePart) (TaskMeasureSelection, error) {
	var selected TaskMeasureSelection
	if !filepath.IsAbs(e.Root) || !valid(world) || world != e.LocalTaskRuleID || !valid(history) ||
		len(parts) == 0 || len(parts) > MaxTaskMeasureParts {
		return selected, bad("Measurement requires an explicitly selected local task-v1 root history and 1–16 public view snippets.")
	}
	w, err := e.find(world)
	if err != nil || w.View == nil {
		return selected, bad("Measurement supports only an explicitly selected local task-v1 root history.")
	}
	for _, part := range parts {
		if !validTaskMeasurePart(part, w.Steps) {
			return selected, bad("Measurement requires an explicitly selected committed positive step number, view path, and either a character range or a public integer/boolean value.")
		}
	}
	if err := ctx.Err(); err != nil {
		return selected, err
	}

	unavailable := bad("Could not verify the explicitly selected single-book, unbranched, committed task-v1 root history; no measurement was made.")
	dir := filepath.Join(e.Root, world, history)
	if timeline.CheckPortableDirectory(dir) != nil {
		return selected, unavailable
	}
	original, physicalID, err := captureLocalBook(dir, true)
	if err != nil {
		return selected, unavailable
	}

	var absent int
	err = timeline.WithCommitted(dir, []*timeline.Session{e.session(w)}, func(committed *timeline.Committed) error {
		book := committed.History()
		for i, part := range parts {
			if err := ctx.Err(); err != nil {
				return err
			}
			// For this unbranched cut, the native step is the exact view boundary.
			step, ok := nativeStepRange(book, part.Step-1, part.Step)
			if !ok || !nativeRootPattern.MatchString(step[0].Digest) {
				absent = i + 1
				return unavailable
			}
			state, err := readView(w, book.States[part.Step])
			if err != nil {
				absent = i + 1
				return unavailable
			}
			view, _ := state["view"].(json.RawMessage)
			value, ok := taskMeasureValue(view, part)
			if !ok {
				absent = i + 1
				return unavailable
			}
			selected.Positions = append(selected.Positions, TaskMeasurePosition{part, step[0].Position, step[0].Digest})
			selected.Parts = append(selected.Parts, value)
		}
		return nil
	})
	if err := ctx.Err(); err != nil {
		return TaskMeasureSelection{}, err
	}
	if absent != 0 {
		return TaskMeasureSelection{}, bad(fmt.Sprintf("The explicitly selected snippet %d is unavailable; no measurements were made.", absent))
	}
	if err != nil || timeline.CheckPortableDirectory(dir) != nil || localSameBook(dir, original) != nil {
		return TaskMeasureSelection{}, unavailable
	}

	// A preview digest is local confirmation, not an authority or a proof
	// supplied by a method. Do not disclose the filesystem identity in it.
	payload, err := json.Marshal(struct {
		World, History, Book string
		Positions            []TaskMeasurePosition
		Parts                []json.RawMessage
	}{world, history, physicalID, selected.Positions, selected.Parts})
	if err != nil {
		return TaskMeasureSelection{}, err
	}
	digest := sha256.Sum256(payload)
	selected.Receipt = "measure-v1:" + hex.EncodeToString(digest[:])
	return selected, nil
}

func validTaskMeasurePart(part TaskMeasurePart, last int) bool {
	if part.Step < 1 || part.Step > last || len(part.Path) == 0 || len(part.Path) > 16 {
		return false
	}
	for _, component := range part.Path {
		switch value := component.(type) {
		case string:
			if value == "" || !utf8.ValidString(value) {
				return false
			}
		case int:
			if value < 0 {
				return false
			}
		default:
			return false
		}
	}
	if part.Runes == nil {
		return true
	}
	lo, hi := part.Runes[0], part.Runes[1]
	return lo >= 0 && hi > lo && hi-lo <= maxTaskMeasureCodePoints
}

func taskMeasureValue(view json.RawMessage, part TaskMeasurePart) (json.RawMessage, bool) {
	for _, component := range part.Path {
		switch selector := component.(type) {
		case string:
			var object map[string]json.RawMessage
			if json.Unmarshal(view, &object) != nil {
				return nil, false
			}
			view = object[selector]
		case int:
			var items []json.RawMessage
			if json.Unmarshal(view, &items) != nil || selector >= len(items) {
				return nil, false
			}
			view = items[selector]
		}
	}
	if part.Runes == nil {
		var number *int64
		var boolean *bool
		return view, (json.Unmarshal(view, &number) == nil && number != nil) ||
			(json.Unmarshal(view, &boolean) == nil && boolean != nil)
	}

	var text *string
	if json.Unmarshal(view, &text) != nil || text == nil {
		return nil, false
	}
	lo, hi := part.Runes[0], part.Runes[1]
	runes := []rune(*text)
	if hi > len(runes) {
		return nil, false
	}
	glyphs := make([]string, 0, hi-lo)
	for _, runeValue := range runes[lo:hi] {
		glyphs = append(glyphs, string(runeValue))
	}
	encoded, err := json.Marshal(glyphs)
	return encoded, err == nil
}
