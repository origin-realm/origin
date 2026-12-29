package counter

import "math/big"

const segmentDynamicLimit = 1 << 18

// segmentExecution interprets only the already checked macro bodies. It uses
// the normal primitive step; abstract macro calls never increment Steps by
// themselves. Definition and concrete branch work has a separate hard cap.
type segmentExecution struct {
	*execution
	machine Machine
	work    int
}

func (s *segmentExecution) spend() {
	if s.work >= segmentDynamicLimit {
		panic(residentLimit("dynamic_work"))
	}
	s.work++
}

func (s *segmentExecution) actions(macros []definition, imported *relayCheck, actions []any, at point) {
	for _, action := range actions {
		s.spend()
		if s.pc == halt {
			panic(decision{Code: "segment_halted"})
		}
		if action == nil {
			changed := s.machine.code[s.pc].register
			s.step(s.machine)
			if s.regs[changed].BitLen() > residentWitnessBits {
				panic(residentLimit("witness_bits"))
			}
			continue
		}
		call := asArray(action, 25)
		if len(call) == 0 {
			format()
		}
		index, ok := macroIndex(call[0])
		if !ok || index >= len(macros) {
			panic(decision{Code: "dependency"})
		}
		if len(call) != macros[index].arity+1 {
			format()
		}
		s.macro(macros, imported, index, segmentArguments(call[1:], at))
	}
}

func (s *segmentExecution) macro(macros []definition, imported *relayCheck, index int, actual []*big.Int) {
	d := macros[index]
	s.requireFrame(d.pc, d.regs, actual)
	if actual[0].Sign() == 0 {
		return // An induction base is a zero-step identity.
	}
	if imported != nil && index == imported.slot {
		// The inherited theorem has its own indices, not the later macro table.
		s.macro(imported.prior.macros, nil, imported.prior.ruleIndex, actual)
		return
	}
	initial := actual
	for actual[0].Sign() > 0 {
		s.spend()
		smaller := new(big.Int).Sub(actual[0], one)
		before := append([]*big.Int{smaller}, actual[1:]...)
		leaf, branch := concreteLeaf(d.proof, point{values: before}, s.spend)
		s.actions(macros, imported, leaf["steps"].([]any), branch)
		target := leaf["target"].([]any)
		actual = append([]*big.Int{smaller}, segmentArguments(target[1:], branch)...)
	}
	s.requireFrame(d.pc, d.end, initial)
}

func (s *segmentExecution) requireFrame(pc int, frame []form, actual []*big.Int) {
	if s.pc != pc {
		panic(decision{Code: "location"})
	}
	for i, expression := range frame {
		if s.regs[i].Cmp(residentEvaluate(expression, actual)) != 0 {
			panic(decision{Code: "register"})
		}
	}
}

func segmentArguments(expressions []any, at point) []*big.Int {
	values := make([]*big.Int, len(expressions))
	for i, expression := range expressions {
		values[i] = residentEvaluate(parseForm(expression, len(at.values)), at.values)
	}
	return values
}
