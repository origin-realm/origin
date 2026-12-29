package localmap

import (
	"encoding/json"
	"maps"
)

// ReturnResult describes a counterfactual within the native step limit.
// Restores includes the resident, every object's location, and what is held.
type ReturnResult struct {
	Returns, Restores bool
	Remaining         int
}

// ReturnAfterMove asks about one open move from a verified full state. It
// never commits an action. A false ok means the selected move cannot be asked.
func (m *Map) ReturnAfterMove(raw []byte, to string) (ReturnResult, bool) {
	return m.returnAfterDeparture(raw, "", to)
}

// ReturnAfterTakeAndMove asks about taking one item here, then moving.
// Both actions are hypothetical and must be legal in order on this cut.
func (m *Map) ReturnAfterTakeAndMove(raw []byte, item, to string) (ReturnResult, bool) {
	if item == "" {
		return ReturnResult{}, false
	}
	return m.returnAfterDeparture(raw, item, to)
}

func (m *Map) returnAfterDeparture(raw []byte, taken, to string) (result ReturnResult, ok bool) {
	var before state
	if json.Unmarshal(raw, &before) != nil {
		return result, false
	}
	after := before
	if taken != "" {
		after.Ground = maps.Clone(before.Ground)
		if m.apply(after.Step+1, &after, action{Op: "take", Target: &taken}) != nil {
			return result, false
		}
	}
	if m.apply(after.Step+1, &after, action{Op: "move", Target: &to}) != nil {
		return result, false
	}
	result.Remaining = steps - after.Step
	result.Returns, result.Restores = m.returnReachability(before, after, taken)
	return result, true
}

// A first representative of (place, hand) suffices for reachability here:
// a move or drop depends only on those two fields, and note changes neither.
// To simulate a take, if this representative lacks the object, it must have
// taken the object at its original location already, or the target trajectory
// must have dropped it here earlier. Either gives an earlier same-place,
// same-hand witness. Thus keeping the earliest real states preserves reachability
// and the step bound; no representative ever fabricates ground positions.
//
// Restoration needs the extra untouched bit. If initially holding an object,
// its moves in any restoring walk contain a route to the original place while
// holding it. If initially empty-handed, each object's carried arcs form a
// balanced flow when restored. Removing them leaves a unit flow on empty-hand
// arcs, which contains a return path. Either projected path is no longer
// than the restoring walk, and an untouched return plainly restores all objects.
//
// If departure takes an item, project its carried arcs from the arrival back
// to its starting place. A restoring walk must also drop it there at least
// once, so the projected path plus a drop fits the same remaining step bound.
// This relies on the v1 law: one hand, take/drop on the spot, gates test only
// the hand, and neither notes nor the passage of steps change those rules.
// Untouched fixes the hand, so there are at most 16*(12+2) representatives.
func (m *Map) returnReachability(before, after state, taken string) (returns, restores bool) {
	type key struct {
		here, hand string
		untouched  bool
	}
	type node struct {
		state     state
		untouched bool
	}
	queue := []node{{after, true}}
	seen := map[key]bool{{after.Here, after.Hand, true}: true}
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		if current.state.Here == before.Here {
			returns = true
			if current.untouched && m.restoredAfterReturn(before, current.state, taken) {
				return true, true
			}
		}
		if current.state.Step == steps {
			continue
		}

		visit := func(op, target string) {
			next := current.state
			moves := op == "move"
			if !moves {
				next.Ground = maps.Clone(next.Ground)
			}
			if m.apply(next.Step+1, &next, action{Op: op, Target: &target}) != nil {
				return
			}
			untouched := current.untouched && moves
			k := key{next.Here, next.Hand, untouched}
			if !seen[k] {
				seen[k] = true
				queue = append(queue, node{next, untouched})
			}
		}
		for _, route := range m.routes[current.state.Here] {
			visit("move", route.To)
		}
		if current.state.Hand == "" {
			for _, item := range m.items {
				visit("take", item.ID)
			}
		} else {
			visit("drop", current.state.Hand)
		}
	}
	return returns, false
}

// The untouched bit starts after departure. If departure took an item,
// restoring the original cut still requires a legal drop within the cap.
func (m *Map) restoredAfterReturn(before, returned state, taken string) bool {
	if taken == "" {
		return true
	}
	returned.Ground = maps.Clone(returned.Ground)
	return m.apply(returned.Step+1, &returned, action{Op: "drop", Target: &taken}) == nil &&
		returned.Hand == before.Hand && maps.Equal(returned.Ground, before.Ground)
}
