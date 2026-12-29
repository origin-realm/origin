package precedent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/lab00/counter"
)

// A native proof leaf accepts at most 64 primitive steps. A later target
// arrival cannot be certified by the primitive-only entry used here.
const maxPairEntrySteps = 64

type pairRole uint8

const (
	firstDrain pairRole = iota
	secondDrain
	accumulator
)

type pairTurn struct {
	order [3]pairRole
	regs  [3]int // indexed by role
}

type pairVisit struct {
	head  int
	steps int
	turn  pairTurn
	regs  [26]int
}

// TransferPair transfers an ordered three-primitive equal-drain rule between
// different counter problems. Both the original and a fresh, private target
// rule are checked by the native problem checker. No proof bytes are returned.
func TransferPair(sourceMachine string, sourceRule []byte, targetMachine string) (Hint, error) {
	source, ok := parseProgram(sourceMachine)
	if !ok {
		return Hint{}, ErrSource
	}
	parsed, ok := readBoundedRule(sourceMachine, source, sourceRule)
	if !ok {
		return Hint{}, ErrSource
	}
	if !acceptedRule(counter.CheckProblemRule(nativeProblem(sourceMachine), sourceRule)) {
		return Hint{}, ErrSource
	}
	turn, ok := source.pairAt(address(parsed.macro.PC[0]))
	if !ok || len(parsed.macro.Proof.Steps) != len(turn.order) || !matchesPair(parsed, turn) {
		return Hint{}, ErrSource
	}

	target, ok := parseProgram(targetMachine)
	if !ok {
		return Hint{}, ErrTarget
	}
	problem := nativeProblem(targetMachine)
	if _, err := counter.ProblemMachine(problem); err != nil {
		return Hint{}, ErrTarget
	}
	if sameRootedProgram(source, target) {
		return Hint{}, ErrSameMachine
	}
	visit, ok := target.reachPair(turn.order, maxPairEntrySteps)
	if !ok {
		return Hint{}, ErrNotApplicable
	}
	if !acceptedRule(counter.CheckProblemRule(problem, visit.body(targetMachine, target.registers))) {
		return Hint{}, ErrNotApplicable
	}
	return pairHint(visit), nil
}

func nativeProblem(machine string) []byte {
	problem, _ := json.Marshal(struct {
		Contract string `json:"contract"`
		Machine  string `json:"machine"`
	}{Contract: "counter.check/v1", Machine: machine})
	return problem
}

// pairAt follows the primitive positive/add successors from this head. Each
// role must act on a different register, and the same head must be reached
// after precisely one decrement of each drain and one increment of the sink.
func (p program) pairAt(head int) (pairTurn, bool) {
	var turn pairTurn
	var seen [26]bool
	pc, drains, increments := head, 0, 0
	for i := range turn.order {
		if pc == halt {
			return pairTurn{}, false
		}
		op := p.code[pc]
		if seen[op.register] {
			return pairTurn{}, false
		}
		seen[op.register] = true
		role := accumulator
		if op.add {
			increments++
		} else {
			if drains == 2 {
				return pairTurn{}, false
			}
			role = pairRole(drains)
			drains++
		}
		turn.order[i], turn.regs[role] = role, op.register
		pc = op.positive
	}
	return turn, pc == head && drains == 2 && increments == 1
}

func matchesPair(parsed boundedRule, turn pairTurn) bool {
	if parsed.macro.Arity != len(parsed.start)-1 {
		return false
	}
	var used [26]bool
	for r, start := range parsed.start {
		end := parsed.end[r]
		drains := r == turn.regs[firstDrain] || r == turn.regs[secondDrain]
		wantStart, wantEnd := 0, 0
		if drains {
			wantStart = 1
		}
		if r == turn.regs[accumulator] {
			wantEnd = 1
		}
		if start[0] != 0 || end[0] != 0 || start[1] != wantStart || end[1] != wantEnd {
			return false
		}
		free := 0
		for column := 2; column < len(start); column++ {
			coefficient := start[column]
			if end[column] != coefficient || coefficient > 1 {
				return false
			}
			if coefficient == 1 {
				if used[column] {
					return false
				}
				used[column] = true
				free++
			}
		}
		if (drains && free != 0) || (!drains && free != 1) {
			return false
		}
	}
	return true
}

// The source gives only an ordered role pattern, never the entry configuration
// or values. The target machine is walked from the real all-zero start.
func (p program) reachPair(order [3]pairRole, limit int) (pairVisit, bool) {
	var turns [26]pairTurn
	var matches [26]bool
	for pc := range p.code {
		turn, ok := p.pairAt(pc)
		if ok && turn.order == order {
			turns[pc], matches[pc] = turn, true
		}
	}

	var registers [26]int
	pc := 0
	for steps := 0; pc != halt && steps <= limit; steps++ {
		if matches[pc] {
			turn := turns[pc]
			first, second := registers[turn.regs[firstDrain]], registers[turn.regs[secondDrain]]
			if first > 0 && first == second {
				return pairVisit{head: pc, steps: steps, turn: turn, regs: registers}, true
			}
		}
		if steps == limit {
			break
		}
		op := p.code[pc]
		switch {
		case op.add:
			registers[op.register]++
			pc = op.positive
		case registers[op.register] > 0:
			registers[op.register]--
			pc = op.positive
		default:
			pc = op.zero
		}
	}
	return pairVisit{}, false
}

// body is built entirely from the target's register order and replayed
// arrival, with the shared count as parameter 0. All non-drain registers
// obtain independent base parameters, including the accumulator.
func (v pairVisit) body(machine string, registers int) []byte {
	arity := registers - 1
	document := rule{Machine: machine, Shapes: []json.RawMessage{}}
	m := macro{PC: label(v.head), Arity: arity}
	m.Proof = leaf{Steps: make([]json.RawMessage, len(v.turn.order)), Target: []json.RawMessage{rawString("again")}}
	drainOne, drainTwo := v.turn.regs[firstDrain], v.turn.regs[secondDrain]
	document.Entry = leaf{
		Steps:  make([]json.RawMessage, v.steps),
		Target: []json.RawMessage{rawString("rule"), json.RawMessage("0"), rawString(strconv.Itoa(v.regs[drainOne]))},
	}
	free := 2
	for register := 0; register < registers; register++ {
		coefficients := make([]string, arity+1)
		for i := range coefficients {
			coefficients[i] = "0"
		}

		if register == drainOne || register == drainTwo {
			coefficients[1] = "1"
			m.Regs = append(m.Regs, strings.Join(coefficients, ","))
			coefficients[1] = "0"
			m.End = append(m.End, strings.Join(coefficients, ","))
			continue
		}

		coefficients[free] = "1"
		free++
		m.Regs = append(m.Regs, strings.Join(coefficients, ","))
		if register == v.turn.regs[accumulator] {
			coefficients[1] = "1"
		}
		m.End = append(m.End, strings.Join(coefficients, ","))
		coefficients[0], coefficients[1] = coefficients[1], "0"
		m.Proof.Target = append(m.Proof.Target, rawString(strings.Join(coefficients, ",")))
		document.Entry.Target = append(document.Entry.Target, rawString(strconv.Itoa(v.regs[register])))
	}
	document.Macros = []macro{m}
	body, _ := json.Marshal(document) // Canonical scalar strings and null steps only.
	return body
}

func rawString(text string) json.RawMessage {
	return json.RawMessage(strconv.Quote(text)) // Surrounds canonical ASCII terms.
}

func pairHint(v pairVisit) Hint {
	head := label(v.head)
	d1, d2, gain := v.turn.regs[firstDrain], v.turn.regs[secondDrain], v.turn.regs[accumulator]
	count := v.regs[d1]
	var actions [3]string
	for i, role := range v.turn.order {
		verb := "decrement by 1"
		if role == accumulator {
			verb = "increment by 1"
		}
		actions[i] = fmt.Sprintf("R%d %s", v.turn.regs[role], verb)
	}
	return Hint{
		Head: head, Drain: d1, Accumulators: []Gain{{Register: gain, PerTurn: 1}},
		Witness:      Witness{Steps: v.steps, PC: head, Register: d1, Value: count},
		Conditions:   fmt.Sprintf("For this machine: %d primitive steps from A with all registers zero reach %s with R%d=R%d=%d. The rule applies at %s when both registers hold the same positive value; all other registers may hold any nonnegative value.", v.steps, head, d1, d2, count, head),
		Construction: fmt.Sprintf("The prior proof supplies the order for one turn of an equal-value, two-register drain. That order was rechecked on this machine: %s, then back to %s. Repeat for as many turns as the initial common value. Both registers reach zero, R%d increases by that value (keeping its starting value), and the other registers are unchanged. Prove the zero-turn identity and the induction step independently.", strings.Join(actions[:], " → "), head, gain),
		Boundary:     fmt.Sprintf("When both registers reach zero, the machine is still at %s. This local rule does not take the zero branch or execute the next instruction, and does not decide the machine's eventual outcome. Submit an independent certificate.", head),
	}
}
