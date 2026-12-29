package entry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func (e Engine) history(d string, w pack.World) (timeline.History, error) {
	kind, err := timeline.Kind(d)
	if err != nil {
		return timeline.History{}, err
	}
	legacy, ok := w.Legacy[kind]
	if !ok {
		return e.session(w).Verify(d)
	}
	h, err := timeline.Verify(d, legacy.Rule)
	if err != nil {
		return timeline.History{}, err
	}
	if legacy.Project != nil {
		var previous []byte
		for i, raw := range h.States {
			h.States[i], err = legacy.Project(previous, raw, h.ForkAt >= 0 && i >= h.ForkAt)
			if err != nil {
				return timeline.History{}, err
			}
			previous = raw
		}
	}
	return h, nil
}

func (e Engine) show(d string, program worldProgram, r Request, shellHistoryDigest bool, emit Emit) error {
	h, err := e.history(d, program.world)
	if err != nil {
		return err
	}
	return e.showVerifiedWithHistoryDigest(program, r, h, shellHistoryDigest, emit)
}

func (e Engine) showVerified(program worldProgram, r Request, h timeline.History, emit Emit) error {
	return e.showVerifiedWithHistoryDigest(program, r, h, false, emit)
}

func (e Engine) showVerifiedWithHistoryDigest(program worldProgram, r Request, h timeline.History, shellHistoryDigest bool, emit Emit) error {
	w := program.world
	_, readsPrivateFork := program.law.GenesisImport()
	if r.Where != "" || r.Level != "" || r.Keys != "" {
		row, err := answer(w, h, r, e.WorldDirs[w.ID])
		if err != nil {
			return err
		}
		if shellHistoryDigest {
			row["history_digest"] = h.Digest
		}
		return emit(row)
	}
	end := len(h.States) - 1
	at := end
	if r.At != nil {
		at = *r.At
	}
	from, to := at, at
	if r.From != nil || r.To != nil {
		from, to = 0, end
		if r.From != nil {
			from = *r.From
		}
		if r.To != nil {
			to = *r.To
		}
	}
	if from > to || to > end || at > end {
		return bad(fmt.Sprintf("This history ends at step %d. Select a valid inclusive range", end))
	}
	state, err := answerState(w, h.States[at])
	if err != nil {
		return err
	}
	position := 1
	events := []Row{}
	if from == 0 {
		events = append(events, Row{"step": 0, "position": 1, "kind": "genesis"})
	}
	for i, v := range h.Events {
		if v.Step <= at {
			position = v.Position
		}
		if v.Step < from || v.Step > to {
			continue
		}
		payload := v.Payload
		ev := Row{"position": v.Position, "step": v.Step, "kind": v.Kind}
		if w.ID == e.LocalTaskRuleID {
			switch v.Kind {
			case "step":
				input, source, err := DecodeRecordedTaskInput(payload)
				if err != nil {
					return err
				}
				payload = input
				if source != nil {
					ev["source"] = source
				}
			case "fork":
				change, source, err := DecodeRecordedTaskFork(payload)
				if err != nil {
					return err
				}
				payload = change
				if source != nil {
					ev["source"] = source
				}
			}
		}
		if v.Kind == "fork" {
			record, err := program.readGenesisFork(v)
			if err != nil {
				return err
			}
			if record != nil {
				if len(e.WorldDirs) == 0 && e.LocalTaskRuleID == "" && e.LocalWinterRuleID == "" {
					ev["lesson_source_root"] = record.SourceDigest
				}
				payload = []byte("{}")
			} else {
				selection, err := decodeActionBorrow(w, v.Step, payload)
				if err != nil {
					return err
				}
				if selection != nil {
					ev["borrow_actions"] = selection
					payload = []byte("{}")
				} else if v.Parent != "" && (reservedGenesisFork(w, v.Step, v.Payload) || !historicalPublicForkPayload(payload)) {
					// A replayed private change is not a public control.
					// A replacement law without its decoder cannot expose it.
					if readsPrivateFork {
						return bad("Cannot disclose unrecognized changes from a native fork")
					}
					payload = []byte("{}")
				}
			}
		}
		if v.Kind == "step" && w.BorrowInput != nil && nativeRootPattern.MatchString(v.Digest) {
			ev["digest"] = v.Digest
		}
		ev["payload"] = json.RawMessage(payload)
		if len(v.Payload) == 0 {
			ev["payload"] = json.RawMessage("{}")
		}
		if v.Kind == "fork" && v.Parent == "" {
			ev["parent_digest"] = v.Digest
			ev["legacy"] = true
		}
		if v.Parent != "" {
			ev["parent"] = v.Parent
			ev["parent_digest"] = v.Digest
		}
		if v.Kind == "fork" || v.Kind == "step" && (i+1 == len(h.Events) || h.Events[i+1].Step != v.Step) {
			raw := h.States[v.Step]
			if v.Kind == "fork" {
				raw = h.ForkState(v)
			}
			snapshot, err := answerState(w, raw)
			if err != nil {
				return err
			}
			values := Row{}
			for _, m := range w.Metrics {
				values[m.Key] = snapshot[m.Key]
			}
			if w.Declaration != nil {
				for _, q := range w.Declaration.Quantities {
					values[q.Key] = snapshot[q.Key]
				}
			}
			ev["metrics"] = values
			if v.Kind == "step" && len(w.EventFields) > 0 {
				ev["details"] = stepEventDetails(w.EventFields, snapshot)
			}
		}
		events = append(events, ev)
	}
	row := Row{"type": "view", "step": at, "position": position, "head": end, "digest": h.Digest, "state": state, "events": events, "verified": true, "picture": w.View != nil}
	if shellHistoryDigest && r.At != nil && r.From == nil && r.To == nil && at < end {
		// The shell needs the historical position for comparison without changing
		// the whole-history proof that other readers of a bare view depend on.
		_, digest, scope, digestPosition := answerAnchor(h, at)
		if scope == "position" && digestPosition == position && nativeRootPattern.MatchString(digest) {
			row["position_digest"] = Row{"position": digestPosition, "digest": digest}
		}
	}
	return emit(row)
}

const (
	shellSceneHeader = "X-Origin-Scene-Root"
	shellSceneLimit  = 6
)

func sceneWindowRequest(r Request) bool {
	return r.World != "" && r.History != "" && r.Other == "" && r.Keys == "" && r.Where == "" && r.Level == "" &&
		r.At != nil && r.From != nil && r.To != nil && *r.From >= 0 && *r.From <= *r.To &&
		*r.To < *r.At && *r.To-*r.From < shellSceneLimit
}

func (e Engine) showSceneWindow(d string, w pack.World, r Request, root string, emit Emit) error {
	lost := bad("Could not verify the previous scene on this branch. Read the current scene again.")
	if w.View == nil || w.Declaration != nil && w.Declaration.Space != nil ||
		w.ID == e.LocalTaskRuleID || w.ID == e.LocalWinterRuleID {
		return lost
	}
	kind, err := timeline.Kind(d)
	if err != nil {
		return lost
	}
	if _, legacy := w.Legacy[kind]; legacy {
		return lost
	}
	h, err := e.session(w).Verify(d)
	if err != nil || h.Digest != root || *r.At >= len(h.States) {
		return lost
	}
	floor := max(0, h.ForkAt)
	from, to := max(*r.From, floor), *r.To
	if to < from {
		return lost
	}
	anchor, err := sceneWindowLine(w, h, *r.At)
	if err != nil || anchor == nil {
		return lost
	}
	scenes := make([]Row, 0, to-from+1)
	for step := to; step >= from; step-- {
		line, err := sceneWindowLine(w, h, step)
		if err != nil {
			return lost
		}
		if line != nil {
			scenes = append(scenes, line)
		}
	}
	return emit(Row{"type": "scene-window", "verified": true, "digest": h.Digest, "head": len(h.States) - 1,
		"anchor": anchor, "floor": floor, "from": from, "to": to, "scenes": scenes})
}

func sceneWindowLine(w pack.World, h timeline.History, step int) (Row, error) {
	// At a fork the final grant at this clock step owns the effective state,
	// not the parent's step grant or an earlier fork at the same step.
	position := 1 // Verified genesis has its own grant.
	next := sort.Search(len(h.Events), func(i int) bool { return h.Events[i].Step > step })
	if next > 0 && h.Events[next-1].Step == step {
		event := h.Events[next-1]
		if event.Kind != "step" && event.Kind != "fork" {
			return nil, nil
		}
		position = event.Position
	} else if step != 0 {
		return nil, nil
	}
	state, err := answerState(w, h.States[step])
	if err != nil {
		return nil, err
	}
	scene, ok := pairedPublicScene(state["atlas_scene"])
	if !ok || scene.Line == "" || !utf8.ValidString(scene.Line) || scene.Line != strings.TrimSpace(scene.Line) ||
		strings.ContainsFunc(scene.Line, func(r rune) bool {
			return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Cs, unicode.Zl, unicode.Zp)
		}) {
		return nil, nil
	}
	return Row{"step": step, "position": position, "line": scene.Line}, nil
}

// Old public controls were flat objects of scalar values. The current
// write declaration does not decide which verified old controls are public:
// ranges, choices, allowed step, and even the declared keys can change.
func historicalPublicForkPayload(payload []byte) bool {
	if object(payload) != nil {
		return false
	}
	var fields map[string]any
	if json.Unmarshal(payload, &fields) != nil {
		return false
	}
	for _, value := range fields {
		switch value.(type) {
		case bool, string, float64:
		default:
			return false
		}
	}
	return true
}

func stepEventDetails(keys []string, snapshot map[string]any) Row {
	fields := Row{}
	for _, key := range keys {
		if value, ok := snapshot[key]; ok {
			fields[key] = value
		}
	}
	return fields
}

// VerifyAll checks the candidate against every already committed history
// without running a step or creating a replacement ledger.
func (e Engine) VerifyAll(id string) error {
	_, err := e.verifyAll(id, "")
	return err
}

// VerifyAllForRun permits a recoverable, unpublished advance only in the
// selected history. It returns that history's verified root for the writer,
// or no root if the selected history does not exist. No history is modified.
func (e Engine) VerifyAllForRun(id, history string) (string, error) {
	if history == "" {
		history = "main"
	}
	return e.verifyAll(id, history)
}

func (e Engine) verifyAll(id, runHistory string) (runRoot string, err error) {
	program, err := e.selectProgram(id)
	if err != nil {
		return "", err
	}
	if err := cleanPath(e.Root, id); err != nil {
		return "", err
	}
	root := filepath.Join(e.Root, id)
	items, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	w := program.world
	e = e.withDeclaredReader(program)
	for _, item := range items {
		if !valid(item.Name()) {
			continue
		}
		if err := cleanPath(root, item.Name()); err != nil {
			return "", err
		}
		if !item.IsDir() {
			continue
		}
		path := filepath.Join(root, item.Name())
		if item.Name() == runHistory {
			runRoot, err = e.session(w).VerifyRunPrefix(path)
		} else {
			_, err = e.history(path, w)
		}
		if err != nil {
			return "", fmt.Errorf("Could not reopen ledger %s: %w", item.Name(), err)
		}
	}
	return runRoot, nil
}

func modelDecisions(h timeline.History) map[int]string {
	out := map[int]string{}
	for _, event := range h.Events {
		if event.Kind != "step" {
			continue
		}
		var a decision
		if json.Unmarshal(event.Payload, &a) == nil && a.Request != "" {
			out[event.Step] = a.Request
		}
	}
	return out
}

func (e Engine) compare(d string, w pack.World, r Request, emit Emit) error {
	if r.At != nil {
		return e.compareProposal(d, w, r, emit)
	}
	base, err := e.history(d, w)
	if err != nil {
		return err
	}
	views, err := comparisonViews(w, base)
	if err != nil {
		return err
	}
	names := strings.Split(r.Other, ",")
	if len(names) > 128 {
		return bad("Compare no more than 128 histories at a time")
	}
	seen := map[string]bool{}
	dist := map[string][]float64{}
	comparisons := []Row{}
	warning := ""
	models := modelDecisions(base)
	for _, name := range names {
		if !valid(name) || seen[name] {
			return bad("Use --other to list distinct history names to compare, separated by commas")
		}
		seen[name] = true
		if err = cleanPath(e.Root, w.ID, name); err != nil {
			return err
		}
		other, err := e.find(w.ID)
		if err != nil {
			return err
		}
		h, err := e.history(filepath.Join(filepath.Dir(d), name), other)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(models, modelDecisions(h)) {
			warning = comparisonModelWarning
		}
		row, _, err := comparisonHistory(other, w.Metrics, name, base, h, views, dist, nil)
		if err != nil {
			return err
		}
		comparisons = append(comparisons, row)
	}
	return emit(comparisonResult(w, comparisons, len(views)-1, dist, warning))
}

const comparisonModelWarning = "Some differences may be due to chance in the model's responses. Compare the distribution across multiple independent responses under the same conditions."

func comparisonResult(w pack.World, comparisons []Row, head int, dist map[string][]float64, warning string) Row {
	return Row{"type": "comparison", "comparisons": comparisons, "metrics": w.Metrics, "head": head, "distribution": dist, "warning": warning}
}

func comparisonViews(w pack.World, h timeline.History) ([]map[string]any, error) {
	views := make([]map[string]any, len(h.States))
	for i, state := range h.States {
		view, err := answerState(w, state)
		if err != nil {
			return nil, err
		}
		views[i] = view
	}
	return views, nil
}

func comparisonHistory(other pack.World, metrics []pack.Metric, name string, base, h timeline.History, views []map[string]any, dist map[string][]float64, observation *comparisonObservation) (Row, map[string]any, error) {
	end := min(len(h.States), len(views)) - 1
	var first *int
	var firstEvent *int
	for i := 0; i < min(len(base.Events), len(h.Events)); i++ {
		if !reflect.DeepEqual(base.Events[i], h.Events[i]) {
			step := min(base.Events[i].Step, h.Events[i].Step)
			firstEvent = &step
			break
		}
	}
	if firstEvent == nil && len(base.Events) != len(h.Events) {
		longer := base.Events
		if len(h.Events) > len(longer) {
			longer = h.Events
		}
		firstEvent = &longer[min(len(base.Events), len(h.Events))].Step
	}
	var last map[string]any
	rows := make([]Row, 0, end+1)
	for i := 0; i <= end; i++ {
		b, err := answerState(other, h.States[i])
		if err != nil {
			return nil, nil, err
		}
		if first == nil && !reflect.DeepEqual(views[i], b) {
			first = &i
		}
		observation.step(i, views[i], b)
		delta := map[string]float64{}
		for _, m := range metrics {
			x, leftNumber := number(views[i][m.Key])
			y, rightNumber := number(b[m.Key])
			if leftNumber && rightNumber && finite(y-x) != nil {
				delta[m.Key] = y - x
			}
			if rightNumber && i == end {
				dist[m.Key] = append(dist[m.Key], y)
			}
		}
		rows = append(rows, Row{"step": i, "delta": delta})
		last = b
	}
	return Row{"other": name, "first": first, "first_event": firstEvent, "rows": rows, "through": end, "other_head": len(h.States) - 1}, last, nil
}
