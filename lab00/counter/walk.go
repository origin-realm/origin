package counter

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const walkLimit = 1_000_000

// Walk steps the machine from a configuration (the all-zero start by default)
// and lists up to count arrivals at one instruction.
func Walk(machine, pc string, regs []string, at string, count int) (string, error) {
	m, err := Parse(machine)
	if err != nil {
		return "", err
	}
	e := newExecution(m)
	if pc != "" {
		i, ok := address(pc, len(m.code))
		if !ok || i == halt {
			return "", errors.New("no such instruction")
		}
		if len(regs) != m.size {
			return "", fmt.Errorf("expected %d registers", m.size)
		}
		e.pc = i
		for j, text := range regs {
			if _, ok := e.regs[j].SetString(strings.TrimSpace(text), 10); !ok || e.regs[j].Sign() < 0 || e.regs[j].BitLen() > 512 {
				return "", errors.New("register values must be nonnegative integers")
			}
		}
	}
	want := halt
	if at != "" {
		i, ok := address(at, len(m.code))
		if !ok || i == halt {
			return "", errors.New("no such instruction")
		}
		want = i
	}
	count = min(max(count, 1), 60)
	var out strings.Builder
	found := 0
	var step int
	for ; step <= walkLimit && found < count; step++ {
		if e.pc == halt {
			fmt.Fprintf(&out, "Halted at step %d %s\n", step, values(e.regs))
			break
		}
		if want == halt || e.pc == want {
			fmt.Fprintf(&out, "At step %d %c %s\n", step, 'A'+e.pc, values(e.regs))
			found++
			if out.Len() > 6000 {
				break
			}
		}
		e.step(m)
	}
	if step > walkLimit {
		out.WriteString("Reached one million steps\n")
	}
	return out.String(), nil
}

func values(regs []big.Int) string {
	parts := make([]string, len(regs))
	for i := range regs {
		parts[i] = regs[i].String()
		if len(parts[i]) > 40 {
			parts[i] = parts[i][:40] + "…"
		}
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// Listing spells the program out, one instruction per line.
func Listing(machine string) (string, error) {
	m, err := Parse(machine)
	if err != nil {
		return "", err
	}
	name := func(i int) string {
		if i == halt {
			return "halt"
		}
		return string(byte('A' + i))
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%d registers (listed from register 0 as [a,b,...])\n", m.size)
	for i, op := range m.code {
		if op.add {
			fmt.Fprintf(&out, "%c: increment register %d → %s\n", 'A'+i, op.register, name(op.nonzero))
		} else {
			fmt.Fprintf(&out, "%c: if register %d is nonzero, decrement it → %s; otherwise → %s\n", 'A'+i, op.register, name(op.nonzero), name(op.zero))
		}
	}
	return out.String(), nil
}
