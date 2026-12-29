package entry

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalHandoffOffer keeps the ordinary card unchanged. InspectHandoff is nil
// when the compiled seat does not offer an opt-in handoff.
type LocalHandoffOffer struct {
	Card           []byte
	LeavingAction  int
	LeavingFields  []string
	OfferedFields  []string
	InspectHandoff func() LocalHandoffFact
}

type LocalHandoffFact struct {
	Type       string            `json:"type"`
	Status     string            `json:"status"`
	ForStep    int               `json:"for_step"`
	SeenAtStep int               `json:"seen_at_step,omitempty"`
	ActionStep int               `json:"action_step,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
}

type localHandoffExchange func(LocalHandoffOffer) ([]byte, error)

// DecideLocalWithHandoff is the ordinary local exchange, with an optional
// handoff only when the installed, compiled seat provides it. Neither HTTP
// nor delayed or continuous exchanges enter this path.
func (e Engine) DecideLocalWithHandoff(ctx context.Context, world, history string, at *int, exchange func(LocalHandoffOffer) ([]byte, error)) error {
	if exchange == nil || e.Worlds != nil || len(e.installedWorlds) == 0 ||
		e.LocalTaskRuleID != "" || e.LocalWinterRuleID != "" {
		return bad("Resident fact handoff only supports a local ordinary seat in an installed world")
	}
	return e.decideLocalWithOutcome(ctx, world, history, at, nil, nil, nil, nil, nil, exchange)
}

func localFactOffer(ctx context.Context, public []byte, question any, seat pack.LocalDecisionSeat, steps int, world string,
	h timeline.History, reader *timeline.Session, dir string, original os.FileInfo) LocalHandoffOffer {
	capability := seat.Handoff
	offer := LocalHandoffOffer{Card: public}
	if capability == nil || !seat.NativeRecord || capability.Kind == "" ||
		capability.Facts == nil || capability.Permit == nil || capability.Record == nil {
		return offer
	}
	head := len(h.States) - 1
	unknown := LocalHandoffFact{Type: capability.Kind, Status: "unknown", ForStep: head + 1}
	offer.InspectHandoff = func() LocalHandoffFact { return unknown }
	if action, fields := capability.Facts(question); head+1 < steps && action > 0 && action == head && len(fields) > 0 {
		offer.LeavingAction = action
		for field := range fields {
			offer.LeavingFields = append(offer.LeavingFields, field)
		}
		slices.Sort(offer.LeavingFields)
	}
	if head < 2 || len(h.Events) == 0 {
		return offer
	}
	last := h.Events[len(h.Events)-1]
	if last.Kind != "step" || last.Step != head || last.Digest != h.Digest {
		return offer
	}
	binding, fields := capability.Permit(head, last.Payload)
	if len(fields) == 0 {
		return offer
	}

	// A fork at the offered boundary replaces the native tip. A replayed
	// permit in a copy or at another boundary cannot match the original seal.
	check := func() bool {
		if ctx.Err() != nil {
			return false
		}
		live, root, err := reader.VerifyPrefix(dir, head-1)
		if err != nil || live.Digest != h.Digest || len(live.States) != len(h.States) {
			return false
		}
		mark, err := localFactMark(dir, original, world, capability.Kind, head-1, root)
		return err == nil && mark == binding && ctx.Err() == nil
	}
	if !check() {
		return offer
	}
	offer.OfferedFields = slices.Clone(fields)
	offer.InspectHandoff = func() LocalHandoffFact {
		if !check() {
			return unknown
		}
		previous, err := seat.Question(head, h.States[head-1])
		if err != nil {
			return unknown
		}
		action, facts := capability.Facts(previous.Question)
		if action != head-1 {
			return unknown
		}
		narrow := make(map[string]string, len(fields))
		for _, field := range fields {
			value, ok := facts[field]
			if !ok {
				return unknown
			}
			narrow[field] = value
		}
		if !check() {
			return unknown
		}
		return LocalHandoffFact{Type: unknown.Type, Status: "known", ForStep: head + 1,
			SeenAtStep: head, ActionStep: action, Fields: narrow}
	}
	return offer
}

func localFactMark(dir string, original os.FileInfo, world, kind string, at int, prefix string) (string, error) {
	current, physical, err := captureLocalBook(dir, true)
	if err != nil || !os.SameFile(original, current) {
		return "", bad("Could not bind the resident fact handoff to the original local book; nothing was recorded")
	}
	// The established opaque local binding does not store the raw physical
	// ID or treat a path or a copied prefix as the original book.
	return localDecisionMark("", world, "", physical, kind+"/v1", at, prefix, nil), nil
}

func localFactInput(offer LocalHandoffOffer, capability *pack.LocalDecisionHandoff, dir string, original os.FileInfo, world, prefix string,
	record func([]byte) ([]byte, error), reply []byte) ([]byte, error) {
	// The caller already checked that reply is one JSON object with no
	// duplicate keys. Ordinary choice-only bytes stay untouched.
	var args map[string]json.RawMessage
	if err := json.Unmarshal(reply, &args); err != nil || args["leave"] == nil {
		return record(reply)
	}
	var fields []string
	choice := args["choice"]
	invalid := errors.New("Fact handoff may contain only the current choice and leave; leave may contain only distinct items that this card permits to be left, or be omitted")
	if offer.LeavingAction == 0 || len(args) != 2 || choice == nil ||
		json.Unmarshal(args["leave"], &fields) != nil || len(fields) == 0 || len(fields) > len(offer.LeavingFields) {
		return nil, invalid
	}
	for i, field := range fields {
		if !slices.Contains(offer.LeavingFields, field) || slices.Contains(fields[:i], field) {
			return nil, invalid
		}
	}
	ordinary := append(append([]byte(`{"choice":`), choice...), '}')
	native, err := record(ordinary)
	if err != nil {
		return nil, err
	}
	binding, err := localFactMark(dir, original, world, capability.Kind, offer.LeavingAction, prefix)
	if err != nil {
		return nil, err
	}
	return capability.Record(native, reply, binding, fields)
}
