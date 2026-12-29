package localmap

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	steps            = 256
	visibleNoteLimit = 3
	seatBinding      = "local-map/v1"
)

var replyDigestPattern = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

type state struct {
	World  string            `json:"world"`
	Step   int               `json:"step"`
	Here   string            `json:"here"`
	Hand   string            `json:"hand,omitempty"`
	Ground map[string]string `json:"ground"`
	Notes  []note            `json:"notes,omitempty"`
}

type note struct {
	Step  int    `json:"step"`
	Place string `json:"place,omitempty"`
	Item  string `json:"item,omitempty"`
	Text  string `json:"text"`
}

type action struct {
	Op     string  `json:"op"`
	Target *string `json:"target,omitempty"`
	Text   *string `json:"text,omitempty"`
	Reason *string `json:"reason,omitempty"`
}

type answer struct {
	Step        int       `json:"step"`
	Action      action    `json:"action"`
	ReplyDigest spec.Hash `json:"reply_digest"`
}

func (m *Map) ID() string { return m.id }

// Program joins this map's deterministic law to the host's restricted seat.
func (m *Map) Program() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat) {
	w := pack.World{
		ID: m.id, Name: m.title, StepUnit: "turn", Steps: steps,
		Initial: m.initial, Advance: m.advance, View: m.view,
		Change: func(int, []byte, []byte) ([]byte, error) {
			return nil, errors.New("Local maps do not support forks or rule changes")
		},
	}
	seat := pack.LocalDecisionSeat{
		Question: m.question, Prior: prior, Binding: seatBinding, NativeRecord: true,
	}
	return w, timeline.ScopedLaw{}, seat
}

func (m *Map) initial() ([]byte, error) {
	s := state{World: m.id, Here: m.start, Ground: make(map[string]string, len(m.items))}
	for _, i := range m.items {
		s.Ground[i.ID] = i.At
	}
	return json.Marshal(s)
}

func (m *Map) advance(step int, previous, raw []byte) ([]byte, error) {
	a, err := decodeAnswer(step, raw)
	if err != nil {
		return nil, err
	}
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if err := m.apply(step, &s, a.Action); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

func decodeAnswer(step int, raw []byte) (answer, error) {
	var nested, actionData json.RawMessage
	var a answer
	if exactObject(raw, map[string]any{pack.LocalAnswerKey: &nested}) != nil ||
		exactObject(nested, map[string]any{"step": &a.Step, "action": &actionData, "reply_digest": &a.ReplyDigest}) != nil ||
		a.Step != step || !replyDigestPattern.MatchString(string(a.ReplyDigest)) {
		return a, errors.New("A map step must include the corresponding original answer from the local resident")
	}
	var err error
	a.Action, err = decodeAction(actionData)
	return a, err
}

func decodeAction(raw []byte) (action, error) {
	var a action
	if err := exactObject(raw, map[string]any{
		"op": &a.Op, "target": &a.Target, "text": &a.Text, "reason": &a.Reason,
	}); err != nil {
		return a, err
	}
	if a.Reason != nil && !validText(*a.Reason, textLimit) {
		return a, errors.New("reason must be single-line text of 1–160 UTF-8 bytes")
	}
	if a.Target != nil && !idPattern.MatchString(*a.Target) {
		return a, errors.New("target must be a valid ID")
	}
	switch a.Op {
	case "move", "take", "drop":
		if a.Target == nil || a.Text != nil {
			return a, errors.New("move, take, and drop require target and must not include text")
		}
	case "note":
		if a.Text == nil || !validText(*a.Text, textLimit) {
			return a, errors.New("note requires single-line text of 1–160 UTF-8 bytes")
		}
	default:
		return a, errors.New("op must be one of move, take, drop, or note")
	}
	return a, nil
}

// apply is the single action rule, used both to reject a reply before taking
// ownership and to reproduce an already committed step during verification.
func (m *Map) apply(step int, s *state, a action) error {
	if s.World != m.id || step != s.Step+1 || step > steps || !m.hasPlace(s.Here) {
		return errors.New("Map step does not match the previous state")
	}
	switch a.Op {
	case "move":
		if !m.canMove(s, *a.Target) {
			return errors.New("Cannot move there from the current location")
		}
		s.Here = *a.Target
	case "take":
		if s.Hand != "" || s.Ground[*a.Target] != s.Here {
			return errors.New("Can only pick up an item at the current location with empty hands")
		}
		s.Hand = *a.Target
		delete(s.Ground, s.Hand)
	case "drop":
		if s.Hand != *a.Target {
			return errors.New("Can only drop the item being held")
		}
		s.Ground[s.Hand] = s.Here
		s.Hand = ""
	case "note":
		n := note{Step: step, Text: *a.Text}
		if a.Target == nil {
			n.Place = s.Here
		} else if s.seesItem(*a.Target) {
			n.Item = *a.Target
		} else {
			return errors.New("Can only leave a mark at the current location or on a visible item")
		}
		s.Notes = append(s.Notes, n)
	}
	s.Step = step
	return nil
}

func (s *state) seesItem(id string) bool {
	return s.Hand == id || s.Ground[id] == s.Here
}

func (r route) open(held string) bool {
	return r.Requires == nil || *r.Requires == held
}

func (m *Map) canMove(s *state, to string) bool {
	for _, r := range m.routes[s.Here] {
		if r.To == to {
			return r.open(s.Hand)
		}
	}
	return false
}

func prior(step int, input []byte) string {
	a, err := decodeAnswer(step, input)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("Direct resident response: %s (reply_digest=%s)", a.Action.Op, a.ReplyDigest)
}
