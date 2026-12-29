package counter

import (
	"encoding/json"
	"math/big"
	"time"
)

type SearchOptions struct {
	Parameters int
	Stride     int
	Modulus    int
	Focus      string
	Deadline   time.Time

	// PrefixSteps caps the concrete entry prefix in original instructions.
	// Zero keeps the default search limits. Symbolic induction is not capped.
	PrefixSteps uint64
}

// The judge accepts at most this many actions in a proof leaf.
const entryActionLimit = 2048

type document struct {
	Machine string      `json:"machine"`
	Entry   wireLeaf    `json:"entry"`
	Shapes  []wireShape `json:"shapes"`
	Macros  []wireShape `json:"macros"`
}

type search struct {
	m      Machine
	opts   SearchOptions
	macros []wireShape
	loops  map[string]int
	budget int
}

type sample struct {
	values []*big.Int
	prefix int
}

type walk struct {
	pc    int
	regs  []form
	path  []event
	steps []any

	originalSteps uint64
}

func (s *search) ready() bool {
	s.budget--
	return s.budget >= 0 && time.Now().Before(s.opts.Deadline)
}

func symbolicStep(m Machine, w *walk) partition {
	op := m.code[w.pc]
	r := op.register
	value := w.regs[r]
	observed := event{pc: w.pc, positive: value[0].Sign() > 0}
	next := op.nonzero
	switch {
	case op.add:
		w.regs[r] = plusOne(value)
	case observed.positive:
		copy := append(form(nil), value...)
		copy[0] = new(big.Int).Sub(value[0], one)
		w.regs[r] = copy
	default:
		for i, coefficient := range value[1:] {
			if coefficient.Sign() != 0 {
				return partition{kind: "prefix", i: i, j: 1}
			}
		}
		next = op.zero
	}
	w.pc = next
	w.path = append(w.path, observed)
	w.steps = append(w.steps, nil)
	return partition{}
}

// accelerate looks only at the nearest previous visit to the current address.
// A nonzero prefixLimit is used only for a concrete, all-constant walk.
func (s *search) accelerate(w *walk, prefixLimit uint64) (split partition, persistent bool) {
	for i := len(w.path) - 1; i >= 0; i-- {
		if w.path[i].pc != w.pc {
			continue
		}
		model, ok := summarizeLoop(s.m, w.path[i:])
		if !ok {
			break
		}
		count, split, unbounded := model.times(w.regs, s.opts.Modulus)
		if split.kind != "" {
			return split, false
		}
		if prefixLimit != 0 && unbounded {
			return partition{}, true
		}
		if count == nil {
			break
		}
		if prefixLimit != 0 {
			remaining := prefixLimit - w.originalSteps
			var cap big.Int
			cap.SetUint64(remaining / uint64(model.actions))
			if count[0].Cmp(&cap) > 0 {
				count[0] = &cap
			}
		}
		useful := count[0].Cmp(one) > 0
		for _, v := range count[1:] {
			useful = useful || v.Sign() > 0
		}
		if !useful || model.arity() > 24 {
			break
		}
		key := model.key()
		index, ok := s.loops[key]
		if !ok {
			if len(s.macros) >= 256 {
				break
			}
			index = len(s.macros)
			s.macros = append(s.macros, model.certificate())
			s.loops[key] = index
		}
		regs, action := model.execute(w.regs, count, index)
		w.regs = regs
		w.steps = append(w.steps, action)
		w.path = w.path[:0]
		if prefixLimit != 0 {
			// The count was capped before conversion and multiplication.
			w.originalSteps += count[0].Uint64() * uint64(model.actions)
		}
		return partition{}, false
	}
	if prefixLimit == 0 && len(w.path) > 48 {
		w.path = append(w.path[:0], w.path[len(w.path)-24:]...)
	}
	return partition{}, false
}

func partitionBasis(split partition, arity, branch int) ([]form, int) {
	return turn{kind: split.kind, i: split.i, j: split.j, m: split.j, branch: branch, last: split.j}.basis(arity)
}

func (s *search) cases(t template, start []form, split partition, depth int) (any, bool) {
	if depth >= 10 {
		return nil, false
	}
	num := split.j
	switch split.kind {
	case "prefix":
		num++
	case "compare":
		num = 2
	}
	node := wireSplit{Split: []any{split.kind, split.i, split.j}}
	for branch := 0; branch < num; branch++ {
		basis, arity := partitionBasis(split, len(start[0])-1, branch)
		result, ok := s.close(t, instantiate(start, basis, arity), depth+1)
		if !ok {
			return nil, false
		}
		node.Cases = append(node.Cases, result)
	}
	return node, true
}

func (s *search) close(t template, start []form, depth int) (any, bool) {
	w := walk{pc: t.pc, regs: append([]form(nil), start...)}
	for len(w.steps) < 384 && w.pc != halt && s.ready() {
		if len(w.steps) != 0 && w.pc == t.pc {
			if args, ok := t.fit(w.regs); ok {
				target := []any{0}
				for _, arg := range args {
					target = append(target, formText(arg))
				}
				return wireLeaf{Steps: w.steps, Target: target}, true
			}
		}
		if split, _ := s.accelerate(&w, 0); split.kind != "" {
			return s.cases(t, start, split, depth)
		}
		if split := symbolicStep(s.m, &w); split.kind != "" {
			return s.cases(t, start, split, depth)
		}
	}
	return nil, false
}

func (s *search) collect() ([][]sample, walk, string) {
	prefixLimit := s.opts.PrefixSteps
	actionLimit := 360
	if prefixLimit != 0 {
		actionLimit = entryActionLimit
	}
	samples := make([][]sample, len(s.m.code))
	w := walk{regs: make([]form, s.m.size), steps: []any{}}
	for r := range w.regs {
		w.regs[r] = zeroForm(0)
	}
	for w.pc != halt {
		switch {
		case prefixLimit != 0 && w.originalSteps >= prefixLimit:
			return samples, w, "step-budget"
		case prefixLimit == 0 && (len(w.steps) >= actionLimit || !s.ready()):
			return samples, w, ""
		case len(w.steps) >= actionLimit:
			return samples, w, "entry-limit"
		case prefixLimit != 0 && !time.Now().Before(s.opts.Deadline):
			return samples, w, "timeout"
		}
		bucket := samples[w.pc]
		if len(bucket) < 40 {
			item := sample{prefix: len(w.steps)}
			for _, value := range w.regs {
				item.values = append(item.values, value[0])
			}
			samples[w.pc] = append(bucket, item)
		}
		beforeMacro := w.originalSteps
		_, persistent := s.accelerate(&w, prefixLimit)
		if persistent {
			// Stop concrete collection, but let induction try the samples.
			return samples, w, "no-certificate"
		}
		if w.originalSteps != beforeMacro {
			// A macro consumed one action and possibly the last original
			// step. Recheck both limits before taking a literal step.
			continue
		}
		symbolicStep(s.m, &w)
		if prefixLimit != 0 {
			w.originalSteps++
		}
	}
	return samples, w, ""
}

func (s *search) certified(entry wireLeaf, shapes []wireShape) []byte {
	d := document{Machine: s.m.text, Entry: entry, Shapes: shapes, Macros: s.macros}
	output, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	result, err := Check(output)
	if err != nil {
		return nil
	}
	var verdict decision
	if json.Unmarshal(result, &verdict) == nil && verdict.Accepted {
		return output
	}
	return nil
}

// Search proposes certificates only. A result is returned only after Check
// has validated it; exhaustion or a time limit is not a halting verdict.
func Search(m Machine, options SearchOptions) []byte {
	proof, _ := SearchWithStatus(m, options)
	return proof
}

// SearchWithStatus runs Search and also reports why a budgeted search left
// the verdict unknown. It returns no status for a proof or an unbudgeted search.
func SearchWithStatus(m Machine, options SearchOptions) (proof []byte, prefixStop string) {
	focus := -1
	if options.Focus != "" {
		var ok bool
		focus, ok = address(options.Focus, len(m.code))
		if !ok || focus == halt {
			if options.PrefixSteps != 0 {
				return nil, "internal-error"
			}
			return nil, ""
		}
	}
	s := &search{m: m, opts: options, budget: 1600, macros: []wireShape{}, loops: map[string]int{}}
	samples, trace, stop := s.collect()
	if trace.pc == halt {
		proof := s.certified(wireLeaf{Steps: trace.steps, Target: "halt"}, []wireShape{})
		if proof == nil && options.PrefixSteps != 0 {
			return nil, "internal-error"
		}
		return proof, ""
	}
	tried := map[string]bool{}
	try := func(pc int, start sample, vectors [][]*big.Int) []byte {
		if !time.Now().Before(options.Deadline) {
			return nil
		}
		t, ok := newTemplate(pc, start.values, vectors)
		if !ok || tried[t.key()] {
			return nil
		}
		tried[t.key()] = true
		s.budget = 1600
		proof, ok := s.close(t, t.frame(), 0)
		if !ok {
			return nil
		}
		shape := wireShape{PC: string(byte('A' + pc)), Arity: len(vectors), Proof: proof}
		for _, row := range t.frame() {
			shape.Regs = append(shape.Regs, formText(row))
		}
		target := []any{0}
		for range vectors {
			target = append(target, "0")
		}
		return s.certified(wireLeaf{Steps: trace.steps[:start.prefix], Target: target}, []wireShape{shape})
	}
	for first := 0; first < 26 && time.Now().Before(options.Deadline); first++ {
		for pc, visits := range samples {
			if (focus >= 0 && focus != pc) || len(visits) <= first+1 || !time.Now().Before(options.Deadline) {
				continue
			}
			base := visits[first]
			var independent [][]*big.Int
			for stride := 1; stride <= options.Stride && first+stride < len(visits); stride++ {
				diff, ok := change(base, visits[first+stride])
				if !ok {
					continue
				}
				if len(diff) == 0 {
					if proof := try(pc, base, nil); proof != nil {
						return proof, ""
					}
					continue
				}
				if proof := try(pc, base, [][]*big.Int{diff}); proof != nil {
					return proof, ""
				}
				if len(independent) < options.Parameters {
					group := append(append([][]*big.Int(nil), independent...), diff)
					if _, ok := newTemplate(pc, base.values, group); ok {
						independent = group
						if len(group) > 1 {
							if proof := try(pc, base, group); proof != nil {
								return proof, ""
							}
						}
					}
				}
			}
		}
	}
	return nil, stop
}

func change(a, b sample) ([]*big.Int, bool) {
	var values []*big.Int
	var gcd big.Int
	for i, v := range a.values {
		delta := new(big.Int).Sub(b.values[i], v)
		if delta.Sign() < 0 {
			return nil, false
		}
		gcd.GCD(nil, nil, &gcd, delta)
		values = append(values, delta)
	}
	if gcd.Sign() == 0 {
		return nil, true
	}
	return values, true
}
