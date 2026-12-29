package counter

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// SegmentInspection describes the submitted actions, not their execution.
type SegmentInspection struct {
	PriorSlot int
	Actions   int
	Calls     []SegmentCall
}

// SegmentCall is one top-level macro action. Position is one-based and
// includes primitive actions; Slot is zero-based. Rounds may be "0".
type SegmentCall struct {
	Position int
	Slot     int
	Rounds   string
}

// InspectSegment projects the action list from two raw segments already
// verified and linked by the host. Inspecting the head itself requires
// byte-identical first and body. Inspection neither proves ancestry nor
// replays or validates the machine's execution.
func InspectSegment(first, body []byte) (result SegmentInspection, err error) {
	defer func() {
		if caught := recover(); caught != nil {
			result = SegmentInspection{}
			if limit, ok := caught.(residentLimit); ok {
				err = limit
			} else {
				err = ErrRejected
			}
		}
	}()
	checkSegmentSize(nil, nil, first)
	checkSegmentSize(nil, nil, body)
	headOnly := bytes.Equal(first, body)
	if !headOnly {
		checkSegmentSize(nil, [][]byte{first}, body)
	}

	head := object(readDocumentDepth(first, residentDepth), "version", "macros", "actions")
	segmentVersion(head)
	budget := residentBudget{}
	budget.definitions(head["macros"], 8)
	arities, prior := inspectSegmentMacros(head["macros"])
	actions := chargeSegment(head["actions"], &budget, true)
	calls := inspectSegmentCalls(actions, arities, prior)
	if !headOnly {
		later := object(readDocumentDepth(body, residentDepth), "version", "parent", "from", "actions")
		segmentVersion(later)
		inspectSegmentReference(later["parent"], later["from"])
		actions = chargeSegment(later["actions"], &budget, false)
		calls = inspectSegmentCalls(actions, arities, prior)
	}
	return SegmentInspection{PriorSlot: prior, Actions: len(actions), Calls: calls}, nil
}

func inspectSegmentMacros(value any) ([]int, int) {
	macros := asArray(value, 8)
	arities := make([]int, len(macros))
	prior := -1
	for i, macro := range macros {
		fields, ok := macro.(map[string]any)
		if !ok {
			format()
		}
		if _, imported := fields["prior_rule"]; imported {
			marker := object(fields, "prior_rule")
			if marker["prior_rule"] != true || prior >= 0 {
				format()
			}
			prior = i
			continue // A's definition and arity are not part of these inputs.
		}
		definition := object(fields, "pc", "arity", "regs", "end", "proof")
		arities[i] = smallNumber(definition["arity"], 8)
		if arities[i] == 0 {
			format()
		}
	}
	if prior < 0 {
		format()
	}
	return arities, prior
}

func inspectSegmentCalls(actions []any, arities []int, prior int) []SegmentCall {
	var calls []SegmentCall
	for i, action := range actions {
		if action == nil {
			continue
		}
		call := asArray(action, 9)
		if len(call) < 2 {
			format()
		}
		slot, ok := macroIndex(call[0])
		if !ok || slot >= len(arities) || (slot != prior && len(call) != arities[slot]+1) {
			format()
		}
		arguments := segmentArguments(call[1:], point{})
		calls = append(calls, SegmentCall{Position: i + 1, Slot: slot, Rounds: arguments[0].String()})
	}
	return calls
}

func inspectSegmentReference(parent, from any) {
	text := asString(parent)
	if len(text) != sha256.Size*2 {
		format()
	}
	digest, err := hex.DecodeString(text)
	if err != nil || hex.EncodeToString(digest) != text {
		format()
	}
	state := object(from, "pc", "regs", "steps", "cost", "used_prior")
	if _, ok := address(asString(state["pc"]), 12); !ok {
		format()
	}
	regs := asArray(state["regs"], 8)
	if len(regs) == 0 {
		format()
	}
	for _, register := range regs {
		inspectSegmentDecimal(register)
	}
	inspectSegmentDecimal(state["steps"])
	smallNumber(state["cost"], residentActions)
	if _, ok := state["used_prior"].(bool); !ok {
		format()
	}
}

func inspectSegmentDecimal(value any) {
	text := asString(value)
	n, err := strconv.ParseUint(text, 10, residentWitnessBits)
	if err != nil || strconv.FormatUint(n, 10) != text {
		format()
	}
}
