package counter

import (
	"math/big"
	"slices"
	"strconv"
)

const (
	relayWitnessWork = 4096 // actions, proof nodes and family candidates
	relayWitnessBits = 4096 // concrete parameters in the witness
)

// relayWitness follows only the branches and macro instances reached from the
// concrete entry. The proof has already been checked: a leaf's target is the
// actual result of its finite, proved steps, so we need not interpret an
// unrelated macro (which may stand for a very long run).
type relayWitness struct {
	checker
	mayUsePrior []bool
	remaining   int
	bits        int
}

func (c checker) newRelayWitness() relayWitness {
	w := relayWitness{checker: c, remaining: relayWitnessWork, bits: relayWitnessBits, mayUsePrior: make([]bool, len(c.macros))}
	if c.relay.resident {
		w.remaining, w.bits = residentWitnessWork, residentWitnessBits
	}
	for i := range c.macros {
		// Only earlier macros can be called, excluding an induction's own
		// smaller instance, which is tracked by the loop in macroUsesPrior.
		w.mayUsePrior[i] = i == c.relay.slot || slices.ContainsFunc(c.relay.edges[i], func(target int) bool {
			return w.mayUsePrior[target]
		})
	}
	return w
}

func (c checker) witnessesPrior(entry any) bool {
	w := c.newRelayWitness()
	var seen map[string]bool
	if c.relay.resident {
		seen = make(map[string]bool)
	}
	node, at := entry, point{}
	for {
		leaf, actual := w.leafAt(node, at)
		if w.callsPrior(leaf, actual) {
			return true
		}
		target, ok := leaf["target"].([]any)
		if !ok { // halt
			return false
		}
		if len(c.shapes) == 0 { // An entry can also justify one reachable rule instance.
			index, _ := macroIndex(target[1])
			return w.mayUsePrior[index] && w.macroUsesPrior(index, w.values(target[2:], actual))
		}
		index := smallNumber(target[0], len(c.shapes)-1)
		shape := c.shapes[index]
		values := w.values(target[1:], actual)
		if seen != nil {
			// A concrete repeat follows the same checked path forever. With
			// no group levels in the resident subset, these are all inputs.
			key := strconv.Itoa(index)
			for _, n := range values {
				key += ":" + strconv.FormatUint(n.Uint64(), 16)
			}
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		at = w.pointAt(shape, values)
		node = shape.proof
	}
}

func witnessNotFound() {
	panic(decision{Code: "relay_unwitnessed", At: "entry"})
}

func (w *relayWitness) spend() {
	if w.remaining <= 0 {
		if w.relay.resident {
			panic(residentLimit("witness_work"))
		}
		witnessNotFound()
	}
	w.remaining--
}

func (w *relayWitness) values(expressions []any, at point) []*big.Int {
	values := make([]*big.Int, len(expressions))
	for i, expr := range expressions {
		form := parseForm(expr, len(at.values))
		if w.relay.resident {
			values[i] = residentEvaluate(form, at.values)
		} else {
			values[i] = evaluate(form, at.values)
			if values[i].BitLen() > w.bits {
				witnessNotFound()
			}
		}
	}
	return values
}

func (w *relayWitness) pointAt(d definition, values []*big.Int) point {
	at := point{values: values, blocks: append([]block(nil), d.blocks...)}
	for i := range at.blocks {
		b := &at.blocks[i]
		actual := values[b.at : b.at+b.width()]
		for {
			w.spend()
			if b.layer > maxLayer {
				witnessNotFound()
			}
			layer := b.family.layer(b.layer)
			for _, value := range layer {
				if value.BitLen() > relayWitnessBits {
					witnessNotFound()
				}
			}
			// The earliest matching level suffices; in particular an
			// induction-base vector is never counted as a positive call.
			if sameValues(actual, layer) {
				break
			}
			b.layer++
		}
	}
	return at
}

func sameValues(left, right []*big.Int) bool {
	return slices.EqualFunc(left, right, func(a, b *big.Int) bool { return a.Cmp(b) == 0 })
}

func (w *relayWitness) leafAt(node any, at point) (map[string]any, point) {
	return concreteLeaf(node, at, w.spend)
}

func concreteLeaf(node any, at point, spend func()) (map[string]any, point) {
	for {
		spend()
		record := node.(map[string]any)
		if split, ok := record["split"]; ok {
			p := proofState{arity: len(at.values), blocks: at.blocks}
			t, _ := p.readSplit(split)
			t.branch = t.side(at)
			at = t.follow(at)
			node = record["cases"].([]any)[t.branch]
		} else {
			return record, at
		}
	}
}

func (w *relayWitness) callsPrior(leaf map[string]any, at point) bool {
	for _, step := range leaf["steps"].([]any) {
		w.spend()
		if step == nil {
			continue
		}
		call := step.([]any)
		index, _ := macroIndex(call[0])
		if w.mayUsePrior[index] && w.macroUsesPrior(index, w.values(call[1:], at)) {
			return true
		}
	}
	return false
}

func (w *relayWitness) macroUsesPrior(index int, actual []*big.Int) bool {
	d := w.macros[index]
	counted := d.counted()
	grouped := len(d.blocks) != 0 && d.blocks[0].at == 0
	for {
		w.spend()
		if (grouped && sameValues(actual[:counted], d.blocks[0].family.start)) ||
			(!grouped && actual[0].Sign() == 0) {
			return false
		}
		if index == w.relay.slot {
			return true
		}

		// The induction body is written over the smaller count. Its
		// concrete branch parameters may change, but "again" retains
		// this same smaller count and supplies the other arguments.
		at := w.pointAt(d, append([]*big.Int(nil), actual...))
		if grouped {
			b := &at.blocks[0]
			b.layer--
			copy(at.values[:counted], b.family.layer(b.layer))
		} else {
			at.values[0] = new(big.Int).Sub(at.values[0], one)
		}
		smaller := at.values[:counted:counted]
		leaf, branch := w.leafAt(d.proof, at)
		if w.callsPrior(leaf, branch) {
			return true
		}
		target := leaf["target"].([]any)
		actual = append(smaller, w.values(target[1:], branch)...)
	}
}
