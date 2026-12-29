package counter

import (
	"math/big"
	"time"
)

type Visit struct {
	State
	Delta     []string   `json:"delta,omitempty"`
	Remainder [][]string `json:"remainder"`
}

// Look shows successive arrivals, including the initial state, without skipping.
func Look(m Machine, count int, moduli []int, deadline time.Time) []Visit {
	e := newExecution(m)
	prior := make([][]big.Int, len(m.code))
	rows := make([]Visit, 0, count)
	for len(rows) < count && time.Now().Before(deadline) {
		row := Visit{State: e.state("visit")}
		for _, modulus := range moduli {
			var residues []string
			for i := range e.regs {
				residue := new(big.Int).Mod(&e.regs[i], big.NewInt(int64(modulus)))
				residues = append(residues, residue.String())
			}
			row.Remainder = append(row.Remainder, residues)
		}
		if e.pc == halt {
			rows = append(rows, row)
			break
		}
		prev := prior[e.pc]
		next := make([]big.Int, m.size)
		for i := range e.regs {
			next[i].Set(&e.regs[i])
			if prev != nil {
				delta := new(big.Int).Sub(&e.regs[i], &prev[i])
				row.Delta = append(row.Delta, delta.String())
			}
		}
		prior[e.pc] = next
		rows = append(rows, row)
		e.step(m)
	}
	return rows
}
