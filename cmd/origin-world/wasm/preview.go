//go:build js && wasm

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/internal/engine"
)

const (
	taskMarker       = "# origin-world: task-v1"
	maxSourceBytes   = 16 << 10
	maxRequestBytes  = 200 << 10
	maxViewBytes     = 2 << 10
	maxResponseBytes = 512 << 10
	maxCut           = 32
	maxSteps         = 32
)

var emptyObject = json.RawMessage("{}")

type previewRequest struct {
	left  string
	right *string
	cut   int
	steps int
}

type previewFrame struct {
	Step int    `json:"step"`
	View string `json:"view"`
}

type previewBranch struct {
	Status string         `json:"status"`
	Frames []previewFrame `json:"frames"`
	Error  string         `json:"error,omitempty"`
}

type previewResult struct {
	Cut             int            `json:"cut"`
	Steps           int            `json:"steps"`
	Prefix          []previewFrame `json:"prefix"`
	Left            previewBranch  `json:"left"`
	Right           *previewBranch `json:"right,omitempty"`
	FirstDifference *int           `json:"firstDifference"`
}

type previewFailure struct {
	Error string `json:"error"`
}

func runPreviewJSON(input string) string {
	request, err := parsePreviewRequest(input)
	if err != nil {
		return encodeFailure(err)
	}
	result, err := runPreview(request)
	if err != nil {
		return encodeFailure(err)
	}
	// The bounded frame count, raw view size and host-generated errors also
	// bound allocation during encoding, including JSON string escaping.
	encoded, err := json.Marshal(result)
	if err != nil {
		return `{"error":"could not encode preview"}`
	}
	if len(encoded) > maxResponseBytes {
		return `{"error":"preview output exceeds 512 KiB"}`
	}
	return string(encoded)
}

func encodeFailure(err error) string {
	encoded, _ := json.Marshal(previewFailure{Error: err.Error()})
	return string(encoded)
}

func parsePreviewRequest(input string) (previewRequest, error) {
	var request previewRequest
	if len(input) > maxRequestBytes || !utf8.ValidString(input) {
		return request, fmt.Errorf("request must be UTF-8 and at most 200 KiB")
	}
	decoder := json.NewDecoder(strings.NewReader(input))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return request, fmt.Errorf("expected a request JSON object")
	}
	var left, right *string
	var cut, steps *int
	// Removing each decoded field rejects duplicates as well as unknown keys.
	fields := map[string]any{"left": &left, "right": &right, "cut": &cut, "steps": &steps}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return request, fmt.Errorf("invalid request JSON object")
		}
		name, ok := token.(string)
		field, known := fields[name]
		if !ok || !known {
			return request, fmt.Errorf("unknown or repeated request field")
		}
		if err := decoder.Decode(field); err != nil {
			return request, fmt.Errorf("invalid value for %s", name)
		}
		delete(fields, name)
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return request, fmt.Errorf("invalid request JSON object")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return request, fmt.Errorf("unexpected data after request JSON object")
	}
	if _, missing := fields["right"]; !missing && right == nil {
		return request, fmt.Errorf("right must be a string when supplied")
	}
	if left == nil {
		return request, fmt.Errorf("left must be a string")
	}
	if cut == nil || *cut < 0 || *cut > maxCut {
		return request, fmt.Errorf("cut must be an integer from 0 through %d", maxCut)
	}
	if steps == nil || *steps < 1 || *steps > maxSteps {
		return request, fmt.Errorf("steps must be an integer from 1 through %d", maxSteps)
	}
	return previewRequest{left: *left, right: right, cut: *cut, steps: *steps}, nil
}

func runPreview(request previewRequest) (previewResult, error) {
	result := previewResult{Cut: request.cut, Steps: request.steps}
	left, err := compileTask(request.left)
	if err != nil {
		return result, fmt.Errorf("left source: %w", err)
	}
	head, err := applyTask(left, "initial", 0, emptyObject, "")
	if err != nil {
		return result, fmt.Errorf("left: %w", err)
	}
	result.Prefix = make([]previewFrame, 0, request.cut+1)
	result.Prefix = append(result.Prefix, head.publicFrame(0))
	for step := 1; step <= request.cut; step++ {
		if head.done {
			return result, fmt.Errorf("left ended at step %d before cut %d", step-1, request.cut)
		}
		head, err = tick(left, head, step)
		if err != nil {
			return result, fmt.Errorf("left could not reach cut %d: %w", request.cut, err)
		}
		result.Prefix = append(result.Prefix, head.publicFrame(step))
	}
	result.Left = runBranch(left, head, request.cut, request.steps)
	if request.right != nil {
		right := forkBranch(*request.right, head, request.cut, request.steps)
		result.Right = &right
		result.FirstDifference = firstDifference(result.Left.Frames, right.Frames)
	}
	return result, nil
}

func forkBranch(source string, parent taskSnapshot, cut, steps int) previewBranch {
	right, err := compileTask(source)
	if err != nil {
		return rejectedBranch(fmt.Errorf("right source: %w", err))
	}
	// Native change receives the selected parent's state at the cut even
	// when that parent is done. Only advance stops at done.
	head, err := applyTask(right, "fork", cut, parent.state, "")
	if err != nil {
		return rejectedBranch(err)
	}
	return runBranch(right, head, cut, steps)
}

func rejectedBranch(err error) previewBranch {
	return previewBranch{Status: "rejected", Frames: []previewFrame{}, Error: err.Error()}
}

func runBranch(program *engine.Program, head taskSnapshot, cut, steps int) previewBranch {
	result := previewBranch{Status: "limit", Frames: make([]previewFrame, 0, steps+1)}
	result.Frames = append(result.Frames, head.publicFrame(cut))
	for step := cut + 1; step <= cut+steps && !head.done; step++ {
		next, err := tick(program, head, step)
		if err != nil {
			result.Status = "rejected"
			result.Error = err.Error()
			return result
		}
		head = next
		result.Frames = append(result.Frames, head.publicFrame(step))
	}
	if head.done {
		result.Status = "ended"
	}
	return result
}

func firstDifference(left, right []previewFrame) *int {
	// Both sides start at the cut and contain consecutive accepted frames.
	for i := 0; i < min(len(left), len(right)); i++ {
		if !equalViews(left[i].View, right[i].View) {
			return &left[i].Step
		}
	}
	return nil
}

func equalViews(left, right string) bool {
	if left == right {
		return true
	}
	// Compare JSON values, not key insertion order. The texts are validated
	// engine output; UseNumber keeps adjacent int64s distinct without floats.
	var a, b any
	leftDecoder := json.NewDecoder(strings.NewReader(left))
	rightDecoder := json.NewDecoder(strings.NewReader(right))
	leftDecoder.UseNumber()
	rightDecoder.UseNumber()
	return leftDecoder.Decode(&a) == nil && rightDecoder.Decode(&b) == nil && reflect.DeepEqual(a, b)
}

func compileTask(source string) (*engine.Program, error) {
	if len(source) > maxSourceBytes || !utf8.ValidString(source) {
		return nil, fmt.Errorf("rule source must be UTF-8 and at most 16 KiB")
	}
	line, _, _ := strings.Cut(source, "\n")
	if strings.TrimSuffix(line, "\r") != taskMarker {
		return nil, fmt.Errorf("expected exact first line %s", taskMarker)
	}
	program, err := engine.Compile([]byte(source))
	if err != nil {
		var line, column int
		if read, _ := fmt.Sscanf(err.Error(), "rule.star:%d:%d:", &line, &column); read == 2 {
			return nil, fmt.Errorf("rule did not compile at line %d, column %d", line, column)
		}
		return nil, fmt.Errorf("rule did not compile in the portable Starlark profile")
	}
	return program, nil
}

type taskFrame struct {
	Phase  string          `json:"phase"`
	Step   int             `json:"step"`
	State  json.RawMessage `json:"state"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data"`
}

type taskSnapshot struct {
	state   json.RawMessage
	view    string
	actions []string
	done    bool
}

func (s taskSnapshot) publicFrame(step int) previewFrame {
	return previewFrame{Step: step, View: s.view}
}

func tick(program *engine.Program, parent taskSnapshot, step int) (taskSnapshot, error) {
	if !slices.Contains(parent.actions, "tick") {
		return taskSnapshot{}, fmt.Errorf("step %d: action \"tick\" is not available", step)
	}
	return applyTask(program, "step", step, parent.state, "tick")
}

func applyTask(program *engine.Program, phase string, step int, state json.RawMessage, action string) (taskSnapshot, error) {
	frame, err := json.Marshal(taskFrame{phase, step, state, action, emptyObject})
	if err != nil {
		return taskSnapshot{}, fmt.Errorf("%s at step %d: could not encode task frame", phase, step)
	}
	raw, err := program.Apply(frame)
	if err != nil {
		// Evaluator diagnostics can interpolate values from the private state.
		return taskSnapshot{}, fmt.Errorf("%s at step %d: rule evaluation failed", phase, step)
	}
	result, err := readTaskResult(raw)
	if err != nil {
		return taskSnapshot{}, fmt.Errorf("%s at step %d: %w", phase, step, err)
	}
	return result, nil
}

func readTaskResult(raw []byte) (taskSnapshot, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return taskSnapshot{}, fmt.Errorf("rule returned invalid JSON")
	}
	if message, ok := fields["error"]; ok && len(fields) == 1 {
		var text string
		if json.Unmarshal(message, &text) == nil && text != "" {
			// This is an author-controlled string, not a public view.
			return taskSnapshot{}, fmt.Errorf("rule refused the frame")
		}
	}
	var done *bool
	var actions []string
	state, view := fields["state"], fields["view"]
	if len(fields) != 4 || !isObject(state) || !isObject(view) ||
		json.Unmarshal(fields["done"], &done) != nil || done == nil ||
		json.Unmarshal(fields["actions"], &actions) != nil || actions == nil || *done != (len(actions) == 0) {
		return taskSnapshot{}, fmt.Errorf("rule must return state and view objects, actions list, and done; only done may have no actions")
	}
	if len(view) > maxViewBytes {
		return taskSnapshot{}, fmt.Errorf("public view exceeds 2 KiB")
	}
	names := make(map[string]bool, len(actions))
	for _, action := range actions {
		if action == "" || names[action] {
			return taskSnapshot{}, fmt.Errorf("task actions must be nonempty unique strings")
		}
		names[action] = true
	}
	return taskSnapshot{state: state, view: string(view), actions: actions, done: *done}, nil
}

func isObject(raw json.RawMessage) bool {
	return bytes.HasPrefix(raw, []byte("{"))
}
