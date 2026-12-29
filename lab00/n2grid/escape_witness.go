package n2grid

import (
	"errors"
	"slices"
)

type escapePlacement struct {
	left      int
	peak      uint64
	exhausted bool
}

func occupiedEscapeCells(x []int) []int {
	var cells []int
	for i, height := range x {
		if height != 0 {
			cells = append(cells, i)
		}
	}
	return cells
}

func (p *escapePlacement) debit(n int) bool {
	if n > p.left {
		p.exhausted = true
		return false
	}
	p.left -= n
	return true
}

// Withdraw all chosen amounts in a virtual grid, then place them one
// at a time. Receivers are disjoint from donors, so pairing each deposit
// with its withdrawal gives a legal ordered path. Partial virtual grids
// are not reported as actual intermediate states.
func (p *escapePlacement) construct(x []int, rows []uint64, cover []int) []move {
	for _, divisor := range []int{0, 2, 1} {
		if !p.debit(len(x) + len(rows)) {
			return nil
		}
		y, square := slices.Clone(x), slices.Clone(rows)
		moves := make([]move, len(cover))
		for i, donor := range cover {
			amount := 1
			if divisor != 0 {
				amount = max(1, y[donor]/divisor)
			}
			if !p.debit(len(y)) {
				return nil
			}
			escapeChange(y, square, donor, -amount)
			moves[i] = move{j: donor, s: amount}
		}
		complete := true
		for i, m := range moves {
			recipient := p.chooseRecipient(y, square, cover, m.s)
			if recipient < 0 {
				complete = false
				break
			}
			if !p.debit(len(y)) {
				return nil
			}
			escapeChange(y, square, recipient, m.s)
			moves[i].i = recipient
		}
		if complete {
			return moves
		}
		if p.exhausted {
			break
		}
	}
	return nil
}

func (p *escapePlacement) chooseRecipient(y []int, rows []uint64, donors []int, amount int) int {
	if !p.debit(len(y) + len(rows)) {
		return -1
	}
	base := slices.Max(rows)
	if base >= p.peak {
		return -1
	}
	present := occupiedEscapeCells(y)
	best, recipient := p.peak, -1
	for i, height := range y {
		if !p.debit(1) {
			return -1
		}
		if transferHeight-height < amount || slices.Contains(donors, i) {
			continue
		}
		s := uint64(amount)
		score := max(base, rows[2*i]+2*s*uint64(height)+s*s)
		for _, j := range present {
			if score >= best {
				break
			}
			if !p.debit(1) {
				return -1
			}
			score = max(score, rows[i+j]+2*s*uint64(y[j]))
		}
		if score < best {
			best, recipient = score, i
			if best == base {
				break
			}
		}
	}
	return recipient
}

func escapeChange(x []int, rows []uint64, i, amount int) {
	step := int64(amount)
	for j, height := range x {
		rows[i+j] += uint64(2 * step * int64(height))
	}
	rows[2*i] += uint64(step * step)
	x[i] += amount
}

func replayEscape(x []int, rows []uint64, moves []move, originalPeak uint64) (*EscapeWitness, []byte, error) {
	y, square := slices.Clone(x), slices.Clone(rows)
	witness := &EscapeWitness{Steps: make([]Transfer, 0, len(moves))}
	for _, m := range moves {
		if m.i == m.j || m.s <= 0 || y[m.j] < m.s || transferHeight-y[m.i] < m.s {
			return nil, nil, errors.New("invalid escape witness move")
		}
		update(square, y, m)
		step, terminal, err := verifyMove(y, m, slices.Max(square))
		if err != nil {
			return nil, nil, err
		}
		witness.Steps = append(witness.Steps, *step)
		witness.FinalPeak, witness.FinalInputSHA = terminal.peak, step.NewInputSHA
		witness.FinalFirstPeakIndex, witness.FinalPeakTies = terminal.first, terminal.count
	}
	if witness.FinalPeak >= originalPeak {
		return nil, nil, errors.New("escape witness does not lower the original peak")
	}
	return witness, transferBytes(y), nil
}
