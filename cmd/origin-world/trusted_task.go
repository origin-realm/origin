package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/engine"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/pack"
)

const taskMarker = "# origin-world: task-v1"
const taskABI = "task-v1"
const taskMaxSteps = 32768

var taskObjectEmpty = json.RawMessage("{}")

type taskLaw struct {
	id      string
	source  string // exact bytes compiled and bound to this law identity
	program *engine.Program
}

func hasTaskMarker(source []byte) bool {
	line, _, _ := bytes.Cut(source, []byte("\n"))
	return string(bytes.TrimSuffix(line, []byte("\r"))) == taskMarker
}

func compileTask(source []byte) (taskLaw, error) {
	if !hasTaskMarker(source) {
		return taskLaw{}, fmt.Errorf("expected exact first line %s", taskMarker)
	}
	program, err := engine.Compile(source)
	if err != nil {
		return taskLaw{}, err
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\x00%s\x00", taskABI, engine.ABI)
	digest.Write(source)
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest.Sum(nil))
	return taskLaw{id: "task-" + strings.ToLower(encoded), source: string(source), program: program}, nil
}

// A host binds one root and its explicitly selected, ordered successors.
type taskHost struct {
	laws  []taskLaw
	index map[string]int
}

func newTaskHost(root taskLaw) taskHost {
	return taskHost{laws: []taskLaw{root}, index: map[string]int{root.id: 0}}
}

func (h *taskHost) appendLaw(law taskLaw) bool {
	if _, exists := h.index[law.id]; exists {
		return false
	}
	h.index[law.id] = len(h.laws)
	h.laws = append(h.laws, law)
	return true
}

type taskState struct {
	Law     string          `json:"law"`
	State   json.RawMessage `json:"state"`
	View    json.RawMessage `json:"view"`
	Actions []string        `json:"actions"`
	Done    bool            `json:"done"`
}

type taskFrame struct {
	Phase  string          `json:"phase"`
	Step   int             `json:"step"`
	State  json.RawMessage `json:"state"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data"`
}

func (h taskHost) world() pack.World {
	control := func(name string) pack.Control {
		return pack.Control{Key: name, Name: name, Type: "string"}
	}
	return pack.World{
		ID: h.laws[0].id, Name: "Trusted author · task-v1", Steps: taskMaxSteps, StepUnit: "step",
		Controls: []pack.Control{control("action"), control("data"), control("law")},
		Initial: func() ([]byte, error) {
			return h.laws[0].apply(taskFrame{"initial", 0, taskObjectEmpty, "", taskObjectEmpty})
		},
		Advance: h.advance, Change: h.change, View: h.view, Finished: h.finished,
		Accepts: func(step int, previous, input []byte) error { _, err := h.advance(step, previous, input); return err },
	}
}

func (h taskHost) saved(raw []byte) (taskState, int, error) {
	var state taskState
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, 0, err
	}
	index, ok := h.index[state.Law]
	if !ok {
		return state, 0, fmt.Errorf("history needs explicitly selected rule %q", state.Law)
	}
	return state, index, nil
}

func (h taskHost) finished(raw []byte) (bool, error) {
	state, _, err := h.saved(raw)
	return state.Done, err
}

func (h taskHost) view(raw []byte) (map[string]any, error) {
	state, _, err := h.saved(raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"law": state.Law, "view": state.View, "actions": state.Actions, "done": state.Done}, nil
}

func (h taskHost) advance(step int, previous, input []byte) ([]byte, error) {
	state, index, err := h.saved(previous)
	if err != nil {
		return nil, err
	}
	if state.Done {
		return nil, fmt.Errorf("task is done")
	}
	request, err := taskRequest(input, "action")
	if err != nil {
		return nil, err
	}
	action := request.first
	if !request.present {
		action = "tick"
	}
	if !slices.Contains(state.Actions, action) {
		return nil, fmt.Errorf("action %q is not available", action)
	}
	return h.laws[index].apply(taskFrame{"step", step, state.State, action, request.data})
}

func (h taskHost) change(step int, previous, input []byte) ([]byte, error) {
	state, index, err := h.saved(previous)
	if err != nil {
		return nil, err
	}
	input, source, err := entry.DecodeRecordedTaskFork(input)
	if err != nil {
		return nil, err
	}
	request, err := taskRequest(input, "law")
	if err != nil {
		return nil, err
	}
	law := h.laws[index]
	if request.present {
		law, err = h.nextLaw(index, request.first)
		if err != nil {
			return nil, err
		}
	}
	if source != nil && (!request.present || source.RuleSHA256 != oh.BytesDigest([]byte(law.source))) {
		return nil, fmt.Errorf("recorded resident rule does not match the explicitly selected successor source")
	}
	return law.apply(taskFrame{"fork", step, state.State, "", request.data})
}

func (h taskHost) selectedSuccessorSource(id string) ([]byte, bool) {
	index, ok := h.index[id]
	if !ok || index == 0 {
		return nil, false
	}
	return []byte(h.laws[index].source), true
}

func (h taskHost) nextLaw(current int, requested string) (taskLaw, error) {
	flag := "--trusted-next"
	if current == 0 {
		flag = "--trusted-fork"
	}
	if current+1 == len(h.laws) {
		return taskLaw{}, fmt.Errorf("fork needs %s selecting exact law %q after %q", flag, requested, h.laws[current].id)
	}
	next := h.laws[current+1]
	if requested != next.id {
		return taskLaw{}, fmt.Errorf("fork from %q needs %s selecting next exact law %q, not %q", h.laws[current].id, flag, next.id, requested)
	}
	return next, nil
}

type taskRequestData struct {
	first   string
	present bool
	data    json.RawMessage
}

func taskRequest(raw []byte, field string) (taskRequestData, error) {
	result := taskRequestData{data: taskObjectEmpty}
	if len(raw) == 0 {
		return result, nil
	}
	if len(raw) > 64<<10 || !utf8.Valid(raw) {
		return result, fmt.Errorf("task request must be UTF-8 and at most 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return result, fmt.Errorf("expected task request object")
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return result, err
		}
		name := key.(string)
		if seen[name] || (name != field && name != "data") {
			return result, fmt.Errorf("unknown or repeated task field %q", name)
		}
		seen[name] = true
		var text *string
		if err = dec.Decode(&text); err != nil || text == nil {
			return result, fmt.Errorf("task field %q must be a string", name)
		}
		if name == field {
			if len(*text) == 0 || len(*text) > 4096 {
				return result, fmt.Errorf("task field %q must have 1–4096 bytes", name)
			}
			result.first, result.present = *text, true
			continue
		}
		data := bytes.TrimSpace([]byte(*text))
		if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
			return result, fmt.Errorf("task data must encode a JSON object")
		}
		result.data = data
	}
	if _, err := dec.Token(); err != nil {
		return result, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return result, fmt.Errorf("unexpected data after task request")
	}
	return result, nil
}

func (law taskLaw) apply(frame taskFrame) ([]byte, error) {
	input, err := json.Marshal(frame)
	if err != nil {
		return nil, err
	}
	raw, err := law.program.Apply(input)
	if err != nil {
		return nil, fmt.Errorf("task %s step %d: %w", frame.Phase, frame.Step, err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if len(fields) == 1 && fields["error"] != nil {
		var message string
		if json.Unmarshal(fields["error"], &message) == nil && message != "" {
			return nil, fmt.Errorf("task refused: %s", message)
		}
	}
	var done *bool
	var actions []string
	state, view := fields["state"], fields["view"]
	if len(fields) != 4 || len(state) == 0 || state[0] != '{' || len(view) == 0 || view[0] != '{' ||
		json.Unmarshal(fields["done"], &done) != nil || done == nil ||
		json.Unmarshal(fields["actions"], &actions) != nil || actions == nil || *done != (len(actions) == 0) {
		return nil, fmt.Errorf("task must return state and view objects, actions list, and done; only done may have no actions")
	}
	names := map[string]bool{}
	for _, action := range actions {
		if action == "" || names[action] {
			return nil, fmt.Errorf("task actions must be nonempty unique strings")
		}
		names[action] = true
	}
	return json.Marshal(taskState{law.id, state, view, actions, *done})
}
