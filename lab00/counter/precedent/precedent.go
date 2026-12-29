// Package precedent transfers a narrow, checked induction method between counter machines.
package precedent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/lab00/counter"
)

var (
	ErrSource        = errors.New("source is not a supported checked drain rule")
	ErrTarget        = errors.New("invalid target counter machine")
	ErrSameMachine   = errors.New("the source and target have the same rooted program")
	ErrNotApplicable = errors.New("no corresponding positive drain loop found in the target's bounded entry walk")
)

const (
	maxRuleBytes   = 16 << 10
	maxEntrySteps  = 256
	maxTargetSteps = 1 << 16
)

// Hint is a local construction on the target, not a certificate or machine verdict.
// Register indices are zero-based; ZeroNext is "*" if the zero branch halts.
type Hint struct {
	Head         string  `json:"head"`
	Drain        int     `json:"drain"`
	Accumulators []Gain  `json:"accumulators"`
	ZeroNext     string  `json:"zero_next"`
	Witness      Witness `json:"target_witness"`
	Conditions   string  `json:"conditions"`
	Construction string  `json:"construction"`
	Boundary     string  `json:"boundary"`
}

// Witness is a target-only observation after Steps primitive instructions
// from A with all registers zero. Register holds Value at PC.
type Witness struct {
	Steps    int    `json:"steps"`
	PC       string `json:"pc"`
	Register int    `json:"register"`
	Value    int    `json:"value"`
}

// Gain is a target register's increment in one positive turn.
type Gain struct {
	Register int `json:"register"`
	PerTurn  int `json:"per_turn"`
}

// Transfer rechecks the source rule against sourceMachine and independently
// finds an applicable, reachable loop in targetMachine. It performs no I/O and
// neither executes external commands nor produces a target certificate.
func Transfer(sourceMachine string, sourceRule []byte, targetMachine string) (Hint, error) {
	source, ok := parseProgram(sourceMachine)
	if !ok {
		return Hint{}, ErrSource
	}
	method, ok := extractMethod(sourceMachine, source, sourceRule)
	if !ok {
		return Hint{}, ErrSource
	}
	target, ok := parseProgram(targetMachine)
	if !ok {
		return Hint{}, ErrTarget
	}
	if sameRootedProgram(source, target) {
		return Hint{}, ErrSameMachine
	}
	for _, visit := range target.reachedDrains(maxTargetSteps) {
		if len(visit.turn.gains) == method.accumulators {
			return mappedHint(method, visit, target), nil
		}
	}
	return Hint{}, ErrNotApplicable
}

type checkedMethod struct {
	primitiveSteps int
	accumulators   int
}

func mappedHint(method checkedMethod, visit drainVisit, target program) Hint {
	witness := visit.witness
	head, drain := witness.PC, witness.Register
	zeroNext := label(target.code[visit.head].zero)
	gains := make([]string, 0, len(visit.turn.gains))
	for _, gain := range visit.turn.gains {
		gains = append(gains, fmt.Sprintf("R%d increases by %d", gain.Register, gain.PerTurn))
	}
	return Hint{
		Head: head, Drain: drain, Accumulators: visit.turn.gains, ZeroNext: zeroNext, Witness: witness,
		Conditions:   fmt.Sprintf("Primitive steps from A with all registers zero: %d to reach %s with R%d=%d. The local rule applies at %s with R%d>0; all other registers need only be nonnegative.", witness.Steps, head, drain, witness.Value, head, drain),
		Construction: fmt.Sprintf("Method from the prior proof: split the loop head into positive and zero branches. The positive branch uses %d primitive instructions to decrement the drained register by 1, add to %d different registers, and return to the same head. Induct from the zero-turn base case. On this machine at %s, the corresponding positive branch takes %d primitive instructions per turn: R%d decreases by 1; %s; then control returns to %s. Prove the turn from this machine's own instructions; do not reuse instruction addresses or increments from the other machine.", method.primitiveSteps, method.accumulators, head, visit.turn.steps, drain, strings.Join(gains, "; "), head),
		Boundary:     fmt.Sprintf("Stop repeating when R%d is zero, still at %s. If the next instruction is executed, it takes the zero branch to %s. This local rule does not decide whether the machine halts; prove that separately and submit a certificate.", drain, head, zeroNext),
	}
}

type leaf struct {
	Steps  []json.RawMessage `json:"steps"`
	Target []json.RawMessage `json:"target"`
}

type macro struct {
	PC    string   `json:"pc"`
	Arity int      `json:"arity"`
	Regs  []string `json:"regs"`
	End   []string `json:"end"`
	Proof leaf     `json:"proof"`
}

type rule struct {
	Machine string            `json:"machine"`
	Macros  []macro           `json:"macros"`
	Shapes  []json.RawMessage `json:"shapes"`
	Entry   leaf              `json:"entry"`
}

type boundedRule struct {
	macro      macro
	start, end [][]int
}

func readBoundedRule(machine string, source program, certificate []byte) (boundedRule, bool) {
	if len(certificate) > maxRuleBytes {
		return boundedRule{}, false
	}
	var document rule
	decoder := json.NewDecoder(bytes.NewReader(certificate))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&document) != nil || document.Machine != machine ||
		len(document.Macros) != 1 || document.Shapes == nil || len(document.Shapes) != 0 {
		return boundedRule{}, false
	}

	m := document.Macros[0]
	if m.Arity < 1 || m.Arity > 24 ||
		!primitiveSteps(m.Proof.Steps, len(source.code)) ||
		!primitiveSteps(document.Entry.Steps, maxEntrySteps) ||
		!boundedTarget(m.Proof.Target, "again", m.Arity-1, m.Arity+1) ||
		!boundedTarget(document.Entry.Target, "rule", m.Arity, 1) {
		return boundedRule{}, false
	}
	start, ok := boundedFrame(m.Regs, source.registers, m.Arity)
	if !ok {
		return boundedRule{}, false
	}
	end, ok := boundedFrame(m.End, source.registers, m.Arity)
	if !ok {
		return boundedRule{}, false
	}
	return boundedRule{macro: m, start: start, end: end}, true
}

func extractMethod(machine string, source program, certificate []byte) (checkedMethod, bool) {
	parsed, ok := readBoundedRule(machine, source, certificate)
	if !ok {
		return checkedMethod{}, false
	}
	// Only bounded, non-recursive leaf proofs reach Check. It still verifies
	// exact document syntax, the induction, and the source's entry witness.
	if !acceptedRule(counter.Check(certificate)) {
		return checkedMethod{}, false
	}
	head := int(parsed.macro.PC[0] - 'A') // Check validated the address.
	turn, ok := source.drainAt(head)
	if !ok || turn.steps != len(parsed.macro.Proof.Steps) || !matchesDrain(parsed.start, parsed.end, source.code[head].register, turn.gains) {
		return checkedMethod{}, false
	}
	return checkedMethod{primitiveSteps: turn.steps, accumulators: len(turn.gains)}, true
}

func acceptedRule(checked []byte, err error) bool {
	var result struct {
		Accepted bool   `json:"accepted"`
		Verdict  string `json:"verdict"`
	}
	return err == nil && json.Unmarshal(checked, &result) == nil && result.Accepted && result.Verdict == "rule"
}
func primitiveSteps(steps []json.RawMessage, limit int) bool {
	if steps == nil || len(steps) > limit {
		return false
	}
	for _, step := range steps {
		if !bytes.Equal(step, []byte("null")) {
			return false
		}
	}
	return true
}

func boundedTarget(target []json.RawMessage, action string, parameters, columns int) bool {
	if len(target) == 0 {
		return false
	}
	var keyword string
	if json.Unmarshal(target[0], &keyword) != nil || keyword != action {
		return false
	}
	args := target[1:]
	if action == "rule" {
		if len(args) == 0 || !bytes.Equal(args[0], []byte("0")) {
			return false
		}
		args = args[1:]
	}
	if len(args) != parameters {
		return false
	}
	for _, raw := range args {
		var value string
		if json.Unmarshal(raw, &value) != nil || boundedForm(value, columns) == nil {
			return false
		}
	}
	return true
}

func boundedFrame(frame []string, registers, arity int) ([][]int, bool) {
	if len(frame) != registers {
		return nil, false
	}
	forms := make([][]int, len(frame))
	for r, expression := range frame {
		forms[r] = boundedForm(expression, arity+1)
		if forms[r] == nil {
			return nil, false
		}
	}
	return forms, true
}

// Limit affine coefficients before Check so even valid proof syntax cannot
// make it perform large integer computations during ledger replay.
func boundedForm(expression string, columns int) []int {
	parts := strings.Split(expression, ",")
	if len(parts) != columns {
		return nil
	}
	form := make([]int, columns)
	for i, part := range parts {
		if len(part) == 0 || len(part) > 6 || (len(part) > 1 && part[0] == '0') {
			return nil
		}
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return nil
			}
			form[i] = form[i]*10 + int(digit-'0')
		}
	}
	return form
}

func matchesDrain(start, end [][]int, drain int, gains []Gain) bool {
	var changes [26]int
	changes[drain] = -1
	for _, gain := range gains {
		changes[gain.Register] = gain.PerTurn
	}
	for column, coefficient := range start[drain] {
		want := 0
		if column == 1 {
			want = 1
		}
		if coefficient != want {
			return false
		}
	}
	for r, form := range start {
		for column, coefficient := range form {
			if column == 1 {
				coefficient += changes[r]
			}
			if end[r][column] != coefficient {
				return false
			}
		}
	}
	return true
}

const halt = -1

type instruction struct {
	register int
	add      bool
	positive int
	zero     int
}

type program struct {
	code      []instruction
	registers int
}

func parseProgram(machine string) (program, bool) {
	// 26 instructions of at most five bytes each, separated by underscores.
	if len(machine) > 6*26-1 {
		return program{}, false
	}
	if _, err := counter.Parse(machine); err != nil {
		return program{}, false
	}

	var result program
	for _, word := range strings.Split(machine, "_") {
		at := strings.IndexAny(word, "+-")
		register, _ := strconv.Atoi(word[:at])
		op := instruction{register: register, add: word[at] == '+', positive: address(word[at+1])}
		if !op.add {
			op.zero = address(word[at+2])
		}
		result.code = append(result.code, op)
		result.registers = max(result.registers, register+1)
	}
	return result, true
}

func address(pc byte) int {
	if pc == '*' {
		return halt
	}
	return int(pc - 'A')
}

func label(pc int) string {
	if pc == halt {
		return "*"
	}
	return string(byte('A' + pc))
}

// Comparing ordered edges from A ignores unreachable padding and rejects
// pure instruction/register renamings, without claiming semantic equivalence.
func sameRootedProgram(source, target program) bool {
	type pair struct{ source, target int }
	instructions := map[int]int{}
	registers := map[int]int{}
	var usedInstructions, usedRegisters [26]bool
	queue := []pair{{0, 0}}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next.source == halt || next.target == halt {
			if next.source != next.target {
				return false
			}
			continue
		}
		if mapped, ok := instructions[next.source]; ok {
			if mapped != next.target {
				return false
			}
			continue
		}
		if usedInstructions[next.target] {
			return false
		}
		instructions[next.source] = next.target
		usedInstructions[next.target] = true

		left, right := source.code[next.source], target.code[next.target]
		if left.add != right.add {
			return false
		}
		if mapped, ok := registers[left.register]; ok {
			if mapped != right.register {
				return false
			}
		} else {
			if usedRegisters[right.register] {
				return false
			}
			registers[left.register] = right.register
			usedRegisters[right.register] = true
		}
		queue = append(queue, pair{left.positive, right.positive})
		if !left.add {
			queue = append(queue, pair{left.zero, right.zero})
		}
	}
	return true
}

type drainTurn struct {
	steps int
	gains []Gain
}

// A supported turn starts with a single guarded decrement, makes only
// increments on different registers, then returns to the guard.
func (p program) drainAt(head int) (drainTurn, bool) {
	first := p.code[head]
	if first.add {
		return drainTurn{}, false
	}
	turn := drainTurn{steps: 1}
	var gains [26]int
	for pc := first.positive; pc != head; pc = p.code[pc].positive {
		if pc == halt || turn.steps >= len(p.code) {
			return drainTurn{}, false
		}
		op := p.code[pc]
		if !op.add || op.register == first.register {
			return drainTurn{}, false
		}
		gains[op.register]++
		turn.steps++
	}
	for register, increment := range gains {
		if increment > 0 {
			turn.gains = append(turn.gains, Gain{Register: register, PerTurn: increment})
		}
	}
	return turn, len(turn.gains) > 0
}

type drainVisit struct {
	head    int
	turn    drainTurn
	witness Witness
}

// reachedDrains records each supported head's first positive arrival, in
// arrival order. Neither the preceding rule nor its fan-out drives this walk.
func (p program) reachedDrains(limit int) []drainVisit {
	turns := make([]drainTurn, len(p.code))
	pending := 0
	for head := range p.code {
		if turn, ok := p.drainAt(head); ok {
			turns[head] = turn
			pending++
		}
	}
	if pending == 0 {
		return nil
	}

	// Each register is at most the number of primitive instructions executed.
	var registers [26]int
	var visits []drainVisit
	pc := 0
	for step := 0; pc != halt; step++ {
		op := p.code[pc]
		value := registers[op.register]
		if turns[pc].steps != 0 && value > 0 {
			visits = append(visits, drainVisit{
				head:    pc,
				turn:    turns[pc],
				witness: Witness{Steps: step, PC: label(pc), Register: op.register, Value: value},
			})
			turns[pc] = drainTurn{}
			pending--
			if pending == 0 {
				break
			}
		}
		if step >= limit {
			break
		}
		switch {
		case op.add:
			registers[op.register]++
			pc = op.positive
		case value > 0:
			registers[op.register]--
			pc = op.positive
		default:
			pc = op.zero
		}
	}
	return visits
}
