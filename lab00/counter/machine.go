package counter

import (
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"
)

const halt = -1

var one = big.NewInt(1)

type instruction struct {
	register int
	add      bool
	nonzero  int
	zero     int
}

type Machine struct {
	text string
	code []instruction
	size int
}

func (m Machine) Instructions() int { return len(m.code) }

func address(label string, size int) (int, bool) {
	if label == "*" {
		return halt, true
	}
	if len(label) != 1 || label[0] < 'A' || int(label[0]-'A') >= size {
		return 0, false
	}
	return int(label[0] - 'A'), true
}

func Parse(text string) (Machine, error) {
	words := strings.Split(text, "_")
	bad := errors.New("invalid counter machine")
	if len(words) > 26 {
		return Machine{}, bad
	}
	m := Machine{text: text}
	for _, word := range words {
		at := strings.IndexAny(word, "+-")
		if at < 1 || at > 2 {
			return Machine{}, bad
		}
		reg, err := strconv.Atoi(word[:at])
		if err != nil || reg < 0 || reg > 25 || strconv.Itoa(reg) != word[:at] {
			return Machine{}, bad
		}
		op := instruction{register: reg, add: word[at] == '+'}
		if (op.add && len(word) != at+2) || (!op.add && len(word) != at+3) {
			return Machine{}, bad
		}
		var ok bool
		op.nonzero, ok = address(word[at+1:at+2], len(words))
		if !ok {
			return Machine{}, bad
		}
		if !op.add {
			op.zero, ok = address(word[at+2:], len(words))
			if !ok {
				return Machine{}, bad
			}
		}
		m.code = append(m.code, op)
		m.size = max(m.size, reg+1)
	}
	return m, nil
}

type State struct {
	PC        string   `json:"pc"`
	Registers []string `json:"regs"`
	Steps     string   `json:"steps"`
	Stopped   bool     `json:"stopped"`
	Reason    string   `json:"reason"`
}

type execution struct {
	pc    int
	regs  []big.Int
	steps big.Int
}

func newExecution(m Machine) *execution {
	return &execution{regs: make([]big.Int, m.size)}
}

func (e *execution) state(reason string) State {
	result := State{PC: "*", Steps: e.steps.String(), Stopped: e.pc == halt, Reason: reason}
	if e.pc != halt {
		result.PC = string(byte('A' + e.pc))
	}
	for i := range e.regs {
		result.Registers = append(result.Registers, e.regs[i].String())
	}
	return result
}

type event struct {
	pc       int
	positive bool
}

func (e *execution) step(m Machine) event {
	op := m.code[e.pc]
	value := &e.regs[op.register]
	observed := event{pc: e.pc, positive: value.Sign() > 0}
	e.pc = op.nonzero
	switch {
	case op.add:
		value.Add(value, one)
	case observed.positive:
		value.Sub(value, one)
	default:
		e.pc = op.zero
	}
	e.steps.Add(&e.steps, one)
	return observed
}

// Run executes until halt, the deadline, or an optional exact step limit.
// An unlimited translation is reported as a stable cycle, not a certificate.
func Run(m Machine, deadline time.Time, limit *big.Int) State {
	execution, reason := run(m, deadline, limit, false)
	return execution.state(reason)
}

func run(m Machine, deadline time.Time, limit *big.Int, observeFullWindow bool) (*execution, string) {
	e := newExecution(m)
	var path [26]event
	var seen [26]int
	for !time.Now().After(deadline) {
		for i := range seen {
			seen[i] = -1
		}
		n := 0
		for e.pc != halt && seen[e.pc] < 0 && (limit == nil || e.steps.Cmp(limit) < 0) {
			seen[e.pc] = n
			path[n] = e.step(m)
			n++
		}
		if e.pc == halt {
			return e, "halt"
		}
		if limit != nil && e.steps.Cmp(limit) >= 0 {
			return e, "steps"
		}
		if !repeat(m, e, path[seen[e.pc]:n], limit) && !observeFullWindow {
			return e, "stable-cycle"
		}
	}
	return e, "deadline"
}

// For iteration k each tested register is current+offset+k*delta.
// The first failing inequality/equality bounds how many whole turns fit.
func repeat(m Machine, e *execution, path []event, limit *big.Int) bool {
	var delta, offset [26]int64
	for _, observed := range path {
		op := m.code[observed.pc]
		if op.add {
			delta[op.register]++
		} else if observed.positive {
			delta[op.register]--
		}
	}
	var count, candidate, value, scratch, divisor big.Int
	bounded := limit != nil
	divisor.SetInt64(int64(len(path)))
	if bounded {
		count.Sub(limit, &e.steps)
		count.Quo(&count, &divisor)
	}
	for _, observed := range path {
		op := m.code[observed.pc]
		r := op.register
		if op.add {
			offset[r]++
			continue
		}
		value.Add(&e.regs[r], scratch.SetInt64(offset[r]))
		hasBound := true
		switch {
		case observed.positive && value.Sign() <= 0, !observed.positive && value.Sign() != 0:
			return true
		case observed.positive && delta[r] < 0:
			candidate.Sub(&value, one)
			candidate.Quo(&candidate, scratch.SetInt64(-delta[r]))
			candidate.Add(&candidate, one)
		case !observed.positive && delta[r] != 0:
			candidate.SetInt64(1)
		default:
			hasBound = false
		}
		if hasBound && (!bounded || candidate.Cmp(&count) < 0) {
			count.Set(&candidate)
			bounded = true
		}
		if observed.positive {
			offset[r]--
		}
	}
	if !bounded {
		return false
	}
	if count.Sign() > 0 {
		for i, change := range delta[:m.size] {
			if change != 0 {
				value.Mul(&count, scratch.SetInt64(change))
				e.regs[i].Add(&e.regs[i], &value)
			}
		}
		value.Mul(&count, &divisor)
		e.steps.Add(&e.steps, &value)
	}
	return true
}
