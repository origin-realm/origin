package n2grid

import "slices"

func scoreFrontierRows(rows []uint64) frontierScore {
	var score frontierScore
	score.addRows(rows)
	return score
}

func (f *frontierScore) addRows(rows []uint64) {
	for _, v := range rows {
		f.addPeak(v)
		f.energy += v * v
	}
}

func (f *frontierScore) addPeak(v uint64) {
	if v > f.peak {
		f.peak, f.ties = v, 1
	} else if v == f.peak {
		f.ties++
	}
}

func (s *frontierSearch) enumerate(x []int, rows []uint64) error {
	y, mid, base := slices.Clone(x), slices.Clone(rows), slices.Clone(rows)
	for j, h := range x {
		for i := range x {
			if j == i {
				continue
			}
			for amount := 1; amount <= h; amount++ {
				if !s.debit(len(x) + 2*len(rows)) {
					return errFrontierWork
				}
				first := move{j, i, amount}
				copy(y, x)
				copy(mid, rows)
				update(mid, x, first)
				y[j] -= amount
				y[i] += amount
				score := scoreFrontierRows(mid)
				if score.peak < s.report.Peak {
					s.accept(frontierPath{moves: [2]move{first}, size: 1, final: score})
				}
				if err := s.continueEvery(y, mid, base, first, score.peak); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// withdrawalRow computes one row after removing q units from j, before
// depositing at any recipient. The subtracted contribution is nonnegative
// and cannot exceed the row: q is bounded by the actual donor height.
func withdrawalRow(y []int, rows []uint64, row, j int, q uint64) uint64 {
	other := row - j
	if other < 0 || other >= len(y) {
		return rows[row]
	}
	removed := 2 * q * uint64(y[other])
	if other == j {
		removed -= q * q
	}
	return rows[row] - removed
}

// Reuse the square after each withdrawal for every possible recipient.
// Adding a nonnegative amount can only raise coefficients. If withdrawal
// alone does not get strictly below the original peak, no placement wins.
func (s *frontierSearch) continueEvery(y []int, rows, base []uint64, first move, intermediate uint64) error {
	var occupied [frontierMaxMass]int
	active := occupied[:0]
	for k, h := range y {
		if h != 0 {
			active = append(active, k)
		}
	}
	blockWork := len(active) + 2*len(rows)
	for _, j := range active {
		height := y[j]
		for amount := 1; amount <= height; amount++ {
			if !s.debit(1) {
				return errFrontierWork
			}
			q := uint64(amount)
			guarded := withdrawalRow(y, rows, s.peakRow, j, q)
			if guarded >= s.report.Peak {
				s.report.Work.RemovalExcluded += len(y) - 1
				continue
			}
			// On a miss the already scored row is reused, so the complete
			// block costs no more budget than a block with no early probe.
			if !s.debit(blockWork - 1) {
				return errFrontierWork
			}
			copy(base, rows)
			for _, k := range active {
				base[j+k] -= 2 * q * uint64(y[k])
			}
			base[2*j] += q * q
			withdrawn := frontierScore{peak: guarded, ties: 1, energy: guarded * guarded}
			withdrawn.addRows(base[:s.peakRow])
			withdrawn.addRows(base[s.peakRow+1:])
			if withdrawn.peak >= s.report.Peak {
				s.report.Work.RemovalExcluded += len(y) - 1
				continue
			}
			y[j] = height - amount
			for i := range y {
				if i == j {
					continue
				}
				score, ok, err := s.scoreDeposit(y, active, base, withdrawn, i, q)
				if err != nil {
					y[j] = height
					return err
				}
				if ok {
					s.accept(frontierPath{moves: [2]move{first, {j, i, amount}}, size: 2, intermediate: intermediate, final: score})
				}
			}
			y[j] = height
		}
	}
	return nil
}

func (s *frontierSearch) scoreDeposit(y []int, active []int, base []uint64, score frontierScore, i int, q uint64) (frontierScore, bool, error) {
	if !s.debit(1) {
		return frontierScore{}, false, errFrontierWork
	}
	diagonal := base[2*i]
	score.addDeposit(diagonal, q*(2*uint64(y[i])+q))
	if score.peak >= s.report.Peak {
		return frontierScore{}, false, nil
	}
	for _, k := range active {
		if i == k {
			continue // diagonal already includes both terms
		}
		// The donor is no longer an occupied cell if all its mass was
		// withdrawn. The post-withdrawal height is supplied by the caller.
		if y[k] == 0 {
			continue
		}
		if !s.debit(1) {
			return frontierScore{}, false, errFrontierWork
		}
		score.addDeposit(base[i+k], 2*q*uint64(y[k]))
		if score.peak >= s.report.Peak {
			return frontierScore{}, false, nil
		}
	}
	return score, true, nil
}

func (f *frontierScore) addDeposit(before, delta uint64) {
	v := before + delta
	// Each changed row appears at most once. When an old peak is raised,
	// all old peak ties cease to count; unaffected old peaks still count.
	f.addPeak(v)
	f.energy += delta * (2*before + delta)
}
