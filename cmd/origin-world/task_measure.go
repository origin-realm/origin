package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const taskMeasureUsage = "Local measurement: origin-world measure --root <absolute history store path> --world <task-v1 ID> --history <unbranched root history> --trusted-rule <absolute root rule path.star> --part '[3,[\"sit\",\"scene\"],5,21]' [--part ...] [--json]\n" +
	"--part starts inside view. Strings are object keys, and nonnegative integers are array indices. Select a positive step number and a zero-based Unicode code point range [lo,hi), not a display-column range. Use [step,path] only for public integers or booleans. Bounds and missing components are never inferred.\n" +
	"The host verifies the selected ledger locally. The measurement method sees only the selected excerpts. Review the preview first. Use the same selection with --expect <receipt> --method <absolute measurement rule path.star> to run the method. The separate task-v1 method runs initial first, then receives only data.parts at virtual step=1 with action=measure. The result is its view. This does not verify the result or write to the ledger."

func runTaskMeasure(ctx context.Context, args []string, emit entry.Emit) error {
	var root, world, history, rulePath, methodPath, expected string
	var parts []entry.TaskMeasurePart
	flags := flag.NewFlagSet("measure", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bind := func(name string, destination *string) {
		flags.Func(name, "", func(value string) error {
			if *destination != "" || strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
				return entry.Invalid("Set each measure argument explicitly, at most once, with a nonempty value.")
			}
			*destination = value
			return nil
		})
	}
	bind("root", &root)
	bind("world", &world)
	bind("history", &history)
	bind("trusted-rule", &rulePath)
	bind("method", &methodPath)
	bind("expect", &expected)
	bindWorldCLIJSON(ctx, flags, "")
	flags.Func("part", "", func(value string) error {
		if len(parts) == entry.MaxTaskMeasureParts {
			return entry.Invalid("measure accepts 1–16 explicitly selected excerpts.")
		}
		part, err := decodeTaskMeasurePart(value)
		if err != nil {
			return err
		}
		parts = append(parts, part)
		return nil
	})
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return emit(entry.Row{"v": 1, "ok": true, "type": "help", "message": taskMeasureUsage})
	} else if err != nil || flags.NArg() != 0 {
		return entry.Invalid(taskMeasureUsage)
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(rulePath) || world == "" || history == "" || len(parts) == 0 {
		return entry.Invalid(taskMeasureUsage)
	}
	if (methodPath == "") != (expected == "") || (methodPath != "" && !filepath.IsAbs(methodPath)) {
		return entry.Invalid("Preview first. To run the method, provide both --expect and the absolute path to the selected measurement .star file.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	law, err := loadTaskMeasureLaw(rulePath)
	if err != nil || law.id != world {
		return entry.Invalid("Select a readable local task-v1 .star file for the root rule. It must match --world exactly.")
	}
	host := newTaskHost(law)
	selected, err := host.bind(entry.Engine{Root: root}).MeasureTaskParts(ctx, world, history, parts)
	if err != nil {
		return err
	}
	response := entry.Row{
		"v": 1, "ok": true, "world": world, "history": history,
		"positions": selected.Positions, "receipt": selected.Receipt,
	}
	if methodPath == "" {
		response["type"] = "task-measure-preview"
		response["parts"] = selected.Parts
		return emit(response)
	}
	if expected != selected.Receipt {
		return entry.Invalid("The preview receipt does not match the current selection. The measurement method was not loaded. Preview again.")
	}
	method, err := loadTaskMeasureLaw(methodPath)
	if err != nil || method.id == law.id {
		return entry.Invalid("Select a separate, readable, portable task-v1 .star file as the measurement method. It was not run.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result, err := applyTaskMeasure(method, selected.Parts)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	response["type"] = "task-measure-result"
	response["method"] = method.id
	response["result"] = result
	return emit(response)
}

func loadTaskMeasureLaw(path string) (taskLaw, error) {
	source, _, err := openCarryRule(path) // Same bounded, ordinary local file gate as explicit carry rules.
	if err != nil {
		return taskLaw{}, err
	}
	return compileTask(source)
}

func decodeTaskMeasurePart(raw string) (entry.TaskMeasurePart, error) {
	var part entry.TaskMeasurePart
	rejected := entry.Invalid("--part must be [step,path,start,end] or [step,path]; path is a JSON array of keys and indices.")
	var tuple []json.RawMessage
	if len(raw) > 4096 || !utf8.ValidString(raw) || json.Unmarshal([]byte(raw), &tuple) != nil ||
		(len(tuple) != 2 && len(tuple) != 4) {
		return part, rejected
	}

	var step *int
	var path []json.RawMessage
	if json.Unmarshal(tuple[0], &step) != nil || step == nil ||
		json.Unmarshal(tuple[1], &path) != nil || len(path) == 0 {
		return part, rejected
	}
	part.Step = *step
	for _, component := range path {
		var key *string
		if json.Unmarshal(component, &key) == nil && key != nil {
			part.Path = append(part.Path, *key)
			continue
		}
		var index *int
		if json.Unmarshal(component, &index) != nil || index == nil {
			return part, rejected
		}
		part.Path = append(part.Path, *index)
	}
	if len(tuple) == 4 {
		var lo, hi *int
		if json.Unmarshal(tuple[2], &lo) != nil || lo == nil ||
			json.Unmarshal(tuple[3], &hi) != nil || hi == nil {
			return part, rejected
		}
		part.Runes = &[2]int{*lo, *hi}
	}
	return part, nil
}

func applyTaskMeasure(method taskLaw, parts []json.RawMessage) (json.RawMessage, error) {
	// This isolated task never sees the native frame, source projection, or
	// locator. The ordinary host enforces the action offered by initial.
	rejected := entry.Invalid("The measurement method did not produce a valid local result. Check that initial offers measure and that step returns the task-v1 format.")
	task := newTaskHost(method).world()
	initial, err := task.Initial()
	if err != nil {
		return nil, rejected
	}
	data, err := json.Marshal(struct {
		Parts []json.RawMessage `json:"parts"`
	}{parts})
	if err != nil {
		return nil, rejected
	}
	input, err := json.Marshal(map[string]string{"action": "measure", "data": string(data)})
	if err != nil {
		return nil, rejected
	}
	after, err := task.Advance(1, initial, input)
	if err != nil {
		return nil, rejected
	}
	view, err := task.View(after)
	if err != nil {
		return nil, rejected
	}
	answer, ok := view["view"].(json.RawMessage)
	if !ok {
		return nil, rejected
	}
	return answer, nil
}
