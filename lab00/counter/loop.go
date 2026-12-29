package counter

import (
	"math/big"
	"strconv"
	"strings"
)

type loop struct {
	pc      int
	delta   []int64
	base    []int64
	fixed   []bool
	actions int
}

// A simple cycle is a translation on registers. Each zero test must remain
// identically zero, and each decreasing register reserves enough for the
// last turn's positive tests.
func summarizeLoop(m Machine, path []event) (loop, bool) {
	x := loop{
		pc: path[0].pc, delta: make([]int64, m.size), base: make([]int64, m.size),
		fixed: make([]bool, m.size), actions: len(path),
	}
	thresholds := make([]int64, m.size)
	for _, visit := range path {
		op := m.code[visit.pc]
		r := op.register
		switch {
		case op.add:
			x.delta[r]++
		case visit.positive:
			thresholds[r] = max(thresholds[r], 1-x.delta[r])
			x.delta[r]--
		case x.fixed[r] && x.base[r] != -x.delta[r]:
			return x, false
		default:
			x.fixed[r] = true
			x.base[r] = -x.delta[r]
		}
	}
	for r, delta := range x.delta {
		if x.fixed[r] {
			if delta != 0 || x.base[r] < thresholds[r] {
				return x, false
			}
		} else {
			x.base[r] = max(0, thresholds[r]+min(0, delta))
		}
	}
	return x, true
}

type wireShape struct {
	PC    string   `json:"pc"`
	Arity int      `json:"arity"`
	Regs  []string `json:"regs"`
	End   []string `json:"end,omitempty"`
	Proof any      `json:"proof"`
}

type wireLeaf struct {
	Steps  []any `json:"steps"`
	Target any   `json:"target"`
}

type wireSplit struct {
	Split []any `json:"split"`
	Cases []any `json:"cases"`
}

func formText(f form) string {
	out := make([]string, len(f))
	for i, v := range f {
		out[i] = v.String()
	}
	return strings.Join(out, ",")
}

func (x loop) key() string {
	var key strings.Builder
	key.WriteByte(byte('A' + x.pc))
	key.WriteString(strconv.Itoa(x.actions))
	for i, change := range x.delta {
		key.WriteByte('_')
		key.WriteString(strconv.FormatInt(change, 10))
		key.WriteByte(':')
		key.WriteString(strconv.FormatInt(x.base[i], 10))
		if x.fixed[i] {
			key.WriteByte('=')
		}
	}
	return key.String()
}

func (x loop) arity() int {
	arity := 1
	for _, fixed := range x.fixed {
		if !fixed {
			arity++
		}
	}
	return arity
}

func (x loop) certificate() wireShape {
	arity := x.arity()
	macro := wireShape{PC: string(byte('A' + x.pc)), Arity: arity}
	target := []any{"again"}
	position := 2
	for i, delta := range x.delta {
		start, end := zeroForm(arity), zeroForm(arity)
		start[0], end[0] = big.NewInt(x.base[i]), big.NewInt(x.base[i])
		start[1], end[1] = big.NewInt(max(0, -delta)), big.NewInt(max(0, delta))
		if !x.fixed[i] {
			start[position], end[position] = one, one
			next := zeroForm(arity)
			next[0] = big.NewInt(max(0, delta))
			next[position] = one
			target = append(target, formText(next))
			position++
		}
		macro.Regs = append(macro.Regs, formText(start))
		macro.End = append(macro.End, formText(end))
	}
	macro.Proof = wireLeaf{Steps: make([]any, x.actions), Target: target}
	return macro
}

type partition struct {
	kind string
	i, j int
}

// times chooses how many cycles to apply, or a partition where divisibility
// or the ordering of two draining registers cannot yet be decided.
// If the guards hold with no draining register, the cycle is unbounded.
func (x loop) times(regs []form, maxMod int) (count form, split partition, unbounded bool) {
	var best form
	for r, delta := range x.delta {
		if regs[r][0].Cmp(big.NewInt(x.base[r])) < 0 {
			return nil, partition{}, false
		}
		if x.fixed[r] {
			if regs[r][0].Cmp(big.NewInt(x.base[r])) != 0 {
				return nil, partition{}, false
			}
			for _, v := range regs[r][1:] {
				if v.Sign() != 0 {
					return nil, partition{}, false
				}
			}
		}
		if delta >= 0 {
			continue
		}
		candidate := zeroForm(len(regs[r]) - 1)
		rate := big.NewInt(-delta)
		var rem big.Int
		candidate[0].Sub(regs[r][0], big.NewInt(x.base[r]))
		candidate[0].Quo(candidate[0], rate)
		for i, v := range regs[r][1:] {
			candidate[i+1].QuoRem(v, rate, &rem)
			if rem.Sign() != 0 {
				if -delta <= int64(maxMod) {
					return nil, partition{kind: "mod", i: i, j: int(-delta)}, false
				}
				return nil, partition{}, false
			}
		}
		if best == nil {
			best = candidate
			continue
		}
		higher, lower := -1, -1
		for i := range best {
			switch best[i].Cmp(candidate[i]) {
			case -1:
				lower = i
			case 1:
				higher = i
			}
		}
		switch {
		case lower < 0:
			best = candidate
		case higher < 0:
			// Existing best is no larger anywhere.
		case higher > 0 && lower > 0:
			return nil, partition{kind: "compare", i: higher - 1, j: lower - 1}, false
		default:
			index := max(higher, lower) - 1
			return nil, partition{kind: "prefix", i: index, j: 1}, false
		}
	}
	return best, partition{}, best == nil
}

func (x loop) execute(regs []form, count form, index int) ([]form, []any) {
	result := make([]form, len(regs))
	action := []any{index, formText(count)}
	for i, expr := range regs {
		delta := big.NewInt(x.delta[i])
		next := zeroForm(len(expr) - 1)
		arg := zeroForm(len(expr) - 1)
		for j, v := range expr {
			next[j].Mul(delta, count[j])
			next[j].Add(next[j], v)
			arg[j].Mul(big.NewInt(min(0, x.delta[i])), count[j])
			arg[j].Add(arg[j], v)
		}
		arg[0].Sub(arg[0], big.NewInt(x.base[i]))
		if !x.fixed[i] {
			action = append(action, formText(arg))
		}
		result[i] = next
	}
	return result, action
}
