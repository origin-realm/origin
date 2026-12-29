// Package exam is the one paper every world takes: the installed ones in tests,
// an author's own each time open loads a new version of it.
package exam

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// Walk is how far the paper walks a world when an author's own is examined and
// in the far pass over the installed ones. A break after it goes unseen.
// Short is the walk that is also taken under the race detector.
const (
	Walk  = 20
	Short = 4
)

// World runs w for walk steps in the empty dir. It compares repeated and resumed journals, checks declared
// observables and conservation, and verifies that accepted edits have visible effects without changing the
// original journal. It also checks that inputs are used and replay pinpoints journal tampering.
func World(dir string, w pack.World, walk int) error {
	steps := min(w.Steps, walk)
	if steps < 2 {
		return fmt.Errorf("the exam requires at least 2 steps; this world declares %d", w.Steps)
	}
	// Keep the edit point early even on long runs: some fields can only be changed in the first few steps.
	half, rule := min(w.Steps, Short)/2, w.Rule()
	path := func(name string) string { return filepath.Join(dir, name) }
	book := func(name string) string { return filepath.Join(dir, name, "history.jsonl") }
	whole, err := timeline.Run(path("whole"), rule, steps)
	if err != nil {
		return fmt.Errorf("run %d steps: %w", steps, err)
	}
	want, err := os.ReadFile(book("whole"))
	if err != nil {
		return err
	}
	same := func(name, what string) error {
		got, err := os.ReadFile(book(name))
		if err == nil && !bytes.Equal(got, want) {
			err = errors.New("journals differ")
		}
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}
	for name, stop := range map[string]int{"again": steps, "resumed": half} {
		for _, until := range []int{stop, steps} {
			if _, err := timeline.Run(path(name), rule, until); err != nil {
				return fmt.Errorf("resume from step %d: %w", stop, err)
			}
		}
		if err := same(name, fmt.Sprintf("resume from step %d to step %d", stop, steps)); err != nil {
			return err
		}
	}
	// Fork a short journal near the edit point so replaying the parent for each fork stays practical.
	short, err := timeline.Run(path("short"), rule, half)
	if err != nil {
		return err
	}
	if w.View == nil && len(w.Metrics) > 0 {
		return errors.New("metrics are declared but View is not implemented")
	}
	for step, state := range whole.States {
		if w.View == nil {
			break
		}
		values, err := viewed(w, state)
		if err != nil {
			return fmt.Errorf("view at step %d: %w", step, err)
		}
		for _, m := range w.Metrics {
			if values[m.Key] == nil {
				return fmt.Errorf("view at step %d is missing declared metric %q", step, m.Key)
			}
		}
	}
	for _, b := range w.Conserves {
		moved, err := balanced(w, b, 0, whole.States)
		if err == nil && !moved {
			err = errors.New("no movement or transfers observed; the run cannot test conservation")
		}
		if err != nil {
			return fmt.Errorf("conservation of “%s”: %w", b.Name, err)
		}
	}
	for i, c := range w.Controls {
		at, values, moved := half, c.Samples(), false
		if c.AtStart {
			at = 0
		}
		for j, value := range values {
			change, fork := edit(c.Key, value), path(fmt.Sprintf("fork%d-%d", i, j))
			var branch timeline.History
			err := w.AllowsFork(at, change)
			if err == nil {
				_, err = timeline.Branch(path("short"), fork, rule, at, change)
			}
			if err == nil {
				branch, err = timeline.Run(fork, rule, steps)
			}
			var after []byte
			if err == nil {
				after, err = w.Change(at, whole.States[at], change)
			}
			for _, next := range values {
				if err == nil {
					_, err = w.Change(at, after, edit(c.Key, next))
				}
			}
			if err != nil {
				return fmt.Errorf("declared edit at step %d setting %s to %s failed: %w", at, c.Key, value, err)
			}
			// An edit may change the total, so measure conservation from the post-edit state.
			for _, b := range w.Conserves {
				if _, err := balanced(w, b, at, branch.States); err != nil {
					return fmt.Errorf("step %d, after setting %s to %s, conservation of “%s”: %w", at, c.Key, value, b.Name, err)
				}
			}
			changed, err := shows(w, at, whole.States[at], after)
			// Some fields only matter early, for example while the print shop has plenty of ink; the earlier fork already tests them.
			if err == nil && !changed && at != 0 {
				if after, err = w.Change(0, whole.States[0], change); err == nil {
					changed, err = shows(w, 0, whole.States[0], after)
				}
			}
			if err != nil {
				return fmt.Errorf("continue after setting %s to %s: %w", c.Key, value, err)
			}
			moved = moved || changed
		}
		if len(values) > 0 && !moved {
			return fmt.Errorf("all edits setting %s to %s were accepted, but no observable changed", c.Key, strings.Join(values, ", "))
		}
		taken, used := "", false
		for _, value := range values {
			input := edit(c.Key, value)
			for _, from := range []int{half, 0} {
				prev := whole.States[from]
				// Use the world's Accepts when provided; otherwise test the rule directly because the
				// admission check rejects the very case where the rule accepts input but ignores it.
				if used || w.Accepts != nil && w.AllowsInput(from+1, prev, input) != nil {
					continue
				}
				plain, err := w.Advance(from+1, prev, []byte("{}"))
				if err != nil {
					return err
				}
				next, err := w.Advance(from+1, prev, input)
				used, taken = err != nil, value // The rule rejected the input instead of silently accepting it.
				if err == nil {
					if used, err = shows(w, from+1, plain, next); err != nil {
						return err
					}
				}
			}
		}
		if taken != "" && !used {
			return fmt.Errorf("the rule accepted %s=%s as step input but did not use it; reject unused input in Accepts or Advance", c.Key, taken)
		}
	}
	if again, err := timeline.Run(path("short"), rule, len(short.States)-1); err != nil || again.Digest != short.Digest {
		return fmt.Errorf("the fork changed the original journal: %v", err)
	}
	lines := bytes.SplitAfter(want, []byte{'\n'})
	lines[whole.Events[half].Position-1][0] = ' ' // The journal is tampered with from this point onward.
	if err := os.WriteFile(book("whole"), want, 0o600); err != nil {
		return err
	}
	if _, err := timeline.Run(path("whole"), rule, steps); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("step %d (", half+1)) {
		return fmt.Errorf("expected a journal error at tampered step %d, got: %v", half+1, err)
	}
	return nil
}

// viewed reads the picture of a state the way a page would: as JSON.
func viewed(w pack.World, state []byte) (out map[string]any, _ error) {
	values, err := w.View(state)
	var raw []byte
	if err == nil {
		raw, err = json.Marshal(values)
	}
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

// balanced adds up one declared Balance from states[from] on: at every later
// step the sum has moved by what came in since, within what is allowed.
func balanced(w pack.World, b pack.Balance, from int, states [][]byte) (moved bool, _ error) {
	if w.View == nil {
		return false, errors.New("View is not implemented; cannot read the quantities to sum")
	}
	var first map[string]any
	in := 0.0
	for step := from; step < len(states); step++ {
		values, err := viewed(w, states[step])
		if err != nil {
			return false, fmt.Errorf("view at step %d: %w", step, err)
		}
		if step == from {
			first = values
			continue
		}
		counts := b.In != ""
		for key, want := range b.Only {
			counts = counts && fmt.Sprint(values[key]) == want
		}
		if counts {
			amount, ok := values[b.In].(float64)
			if b.Amounts != nil {
				amount, ok = b.Amounts[fmt.Sprint(values[b.In])]
			}
			if !ok {
				return false, fmt.Errorf("step %d: no transfer amount is defined for %s=%v", step, b.In, values[b.In])
			}
			in += amount
		}
		now := 0.0
		for key, weight := range b.Sum {
			a, ok := values[key].(float64)
			z, had := first[key].(float64)
			if !ok || !had {
				return false, fmt.Errorf("view at step %d: %q is not numeric", step, key)
			}
			now += weight * (a - z)
		}
		moved = moved || now != 0 || in != 0
		if !(math.Abs(now-in) <= b.Within) {
			return false, fmt.Errorf("balance at step %d: since step %d, expected a change of %v, got %v", step, from, in, now)
		}
	}
	return moved, nil
}

// shows advances both states without input and checks visible values (declared observables and cells,
// excluding the edits themselves). Copying unused input into state is not enough. Stop at the first difference.
func shows(w pack.World, step int, a, b []byte) (bool, error) {
	seen := func(state []byte) ([]byte, error) {
		if w.View == nil {
			return state, nil // Without a view, the state itself is the only comparison.
		}
		values, err := w.View(state)
		out := map[string]any{}
		for _, m := range w.Metrics {
			if !slices.ContainsFunc(w.Controls, func(c pack.Control) bool { return c.Key == m.Key }) {
				out[m.Key] = values[m.Key]
			}
		}
		if err == nil && w.Cells != nil {
			out[""], err = w.Cells(state)
		}
		raw, jsonErr := json.Marshal(out)
		return raw, errors.Join(err, jsonErr)
	}
	for ; ; step++ {
		// Byte-identical states stay identical. Run one branch, checking its view at every step.
		// This is the common case for a no-op edit; running both branches would double the work.
		same := bytes.Equal(a, b)
		x, errX := seen(a)
		y, errY := x, errX
		if !same {
			y, errY = seen(b)
		}
		if err := errors.Join(errX, errY); err != nil || !bytes.Equal(x, y) {
			return err == nil, err
		}
		if step >= w.Steps {
			return false, nil
		}
		a, errX = w.Advance(step+1, a, []byte("{}"))
		if same {
			b, errY = a, nil
		} else {
			b, errY = w.Advance(step+1, b, []byte("{}"))
		}
		if err := errors.Join(errX, errY); err != nil {
			return false, err
		}
	}
}

func edit(key, value string) []byte { return fmt.Appendf(nil, "{%q:%s}", key, value) }
