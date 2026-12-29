package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// Allows reports whether every key of a change is an ordinary declared control, given
// once, with a value of its declared type, range or choice. Whoever writes a
// new change asks first. Replay never asks: narrowing a range later must not
// close a history that was already written.
func (w World) Allows(change []byte) error {
	_, err := namedControls(w.Controls, change)
	return err
}

// AllowsFork checks the syntax of a change made at a fork after step at.
func (w World) AllowsFork(at int, change []byte) error {
	named, err := namedControls(w.ForkControls(), change)
	for _, c := range named {
		if err == nil && c.AtStart && at != 0 {
			err = fmt.Errorf("“%s” can only be changed at step 0; fork with --at 0", c.Name)
		}
	}
	return err
}

// AllowsInput is Allows for something given while a step runs: this step must
// also read it. Replay never asks this either.
func (w World) AllowsInput(step int, previous, input []byte) error {
	named, err := namedControls(w.Controls, input)
	if err != nil || len(named) == 0 {
		return err
	}
	for _, c := range named {
		if c.AtStart {
			return fmt.Errorf("“%s” can only be changed on a fork at step 0, not as step input", c.Name)
		}
	}
	if w.Accepts != nil {
		return w.Accepts(step, previous, input)
	}
	return w.uses(step, previous, input, named)
}

// uses refuses an input the rule takes and never reads: no value it may be
// given leads anywhere {} does not. A value equal to the default is fine as
// long as another one matters. An error from the rule is its own refusal.
func (w World) uses(step int, previous, input []byte, named []Control) error {
	plain, err := w.Advance(step, previous, []byte("{}"))
	if err != nil {
		return err
	}
	var given map[string]json.RawMessage
	if err := json.Unmarshal(input, &given); err != nil {
		return err
	}
	for _, c := range named {
		values := append([]string{string(given[c.Key])}, c.Samples()...)
		if len(values) == 1 {
			continue // free text: one value proves nothing
		}
		if !slices.ContainsFunc(values, func(v string) bool {
			next, err := w.Advance(step, previous, fmt.Appendf(nil, "{%q:%s}", c.Key, v))
			return err != nil || !bytes.Equal(plain, next)
		}) {
			return fmt.Errorf("“%s” has no effect as step input; fork to change it", c.Name)
		}
	}
	return nil
}

// Samples are the declared values worth trying: every choice, or both ends.
func (c Control) Samples() (values []string) {
	switch {
	case c.Type == "boolean" && len(c.Choices) > 0:
		return c.Choices
	case c.Type == "boolean":
		return []string{"true", "false"}
	case len(c.Choices) > 0:
		for _, choice := range c.Choices {
			raw, _ := json.Marshal(choice)
			values = append(values, string(raw))
		}
		return values
	case c.Type == "string":
		return nil
	case c.Min < c.Max:
		return []string{fmt.Sprint(c.Min), fmt.Sprint(c.Max)}
	}
	return []string{"0", "1"}
}

// ForkControls describes the syntax of both ordinary and history-dependent
// fork edits. The rule, not this list, decides which apply at a given cut.
func (w World) ForkControls() []Control {
	if len(w.HistoryForkControls) == 0 {
		return w.Controls
	}
	return slices.Concat(w.Controls, w.HistoryForkControls)
}

// namedControls checks an edit against its allowed controls.
func namedControls(controls []Control, change []byte) (named []Control, _ error) {
	if len(bytes.TrimSpace(change)) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(change))
	if open, err := d.Token(); err != nil || open != json.Delim('{') {
		return nil, errors.New("the edit must be a JSON object, such as {}")
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		key, _ := token.(string)
		var raw json.RawMessage
		if err != nil || d.Decode(&raw) != nil {
			return nil, errors.New("the edit is not a complete JSON object")
		}
		if seen[key] {
			return nil, fmt.Errorf("%q appears twice", key)
		}
		seen[key] = true
		i := slices.IndexFunc(controls, func(c Control) bool { return c.Key == key })
		if i < 0 {
			return nil, fmt.Errorf("this world has no editable control named %q", key)
		}
		if err := controls[i].allows(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		named = append(named, controls[i])
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("unexpected data after the edit object")
	}
	return named, nil
}

func (c Control) allows(raw json.RawMessage) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	switch v := value.(type) {
	case string:
		if len(c.Choices) > 0 && !slices.Contains(c.Choices, v) {
			return fmt.Errorf("choose one of %q", c.Choices)
		}
		if c.Type == "string" || c.Type == "" && len(c.Choices) > 0 {
			return nil
		}
	case bool:
		if c.Type == "boolean" && (len(c.Choices) == 0 || slices.Contains(c.Choices, string(raw))) {
			return nil
		}
	case float64:
		if c.Type == "boolean" || c.Type == "string" || len(c.Choices) > 0 {
			break
		}
		if c.Type == "integer" && v != math.Trunc(v) {
			return errors.New("expected an integer")
		}
		if c.Min < c.Max && (v < c.Min || v > c.Max) {
			return fmt.Errorf("expected a value between %v and %v", c.Min, c.Max)
		}
		return nil
	}
	return errors.New("wrong value type")
}
