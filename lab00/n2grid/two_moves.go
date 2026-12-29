package n2grid

import (
	"cmp"
	"errors"
	"slices"
)

type move struct{ j, i, s int }
type pair [2]move

var errLookahead = errors.New("two-step work limit exceeded; no complete optimum")

// A single grid has low=high and exact gaps. For a set of intermediate
// grids use elementwise height bounds and the *largest* gap of each row.
// The resulting set is a superset of the union of all winning transfers.
func candidates(low, high []int, gap []uint64, capMoves, rowLimit int, w *TransferWork, firstBand uint64) ([]move, error) {
	g := searchGrid{x: high, gap: gap}
	for i, h := range high {
		if h > 0 {
			g.donors = append(g.donors, i)
		}
	}
	if len(g.donors) == 0 {
		return nil, nil
	}
	slices.SortFunc(g.donors, func(a, b int) int { return cmp.Or(cmp.Compare(high[b], high[a]), cmp.Compare(a, b)) })
	g.rows = make([]int, len(gap))
	for k := range gap {
		g.rows[k] = k
	}
	slices.SortFunc(g.rows, g.byGap)
	// At the second depth a subset suffices for screening: omitted
	// constraints are checked on the exact terminal grid before accepting.
	g.rows = g.rows[:min(len(g.rows), rowLimit)]
	var pool []move
	var excluded searchGrid
	for i, h := range low {
		if h == transferHeight {
			continue
		}
		// Using low for each positive term and high for each negative
		// term can only relax a row. With one grid these are exact.
		candidate := func(j int) error {
			if i == j || g.at(j) == 0 {
				return nil
			}
			end, err := g.tightenFrom(low, g.rows, i, j, min(transferHeight-h, high[j]), w, transferBudget)
			if err != nil || end == 0 {
				return err
			}
			a, b := crossIntervals(low[j]-high[i], gap[i+j], end)
			if a == 0 && b > end {
				return nil
			}
			if excluded.gap == nil && a+end-b+1 > capMoves-len(pool) {
				if firstBand == 0 {
					return errLookahead
				}
				// A full, exact first scan is allowed to subtract the
				// unwanted lower part of the peak band before expanding.
				excluded = g
				excluded.gap = make([]uint64, len(gap))
				for k, v := range gap {
					excluded.gap[k] = v - firstBand
				}
				pool, err = excluded.compactPeakBand(pool, capMoves, w, firstBand)
				if err != nil {
					return err
				}
			}
			if excluded.gap != nil {
				pool, err = excluded.appendPeakBand(pool, move{j, i, end}, capMoves, w, firstBand)
				return err
			}
			for s := 1; s <= a; s++ {
				pool = append(pool, move{j, i, s})
			}
			for s := b; s <= end; s++ {
				pool = append(pool, move{j, i, s})
			}
			return nil
		}
		// A pooled grid may have no common peak. With no positive
		// threshold, scan every possible donor directly.
		initial := 0
		if gap[g.rows[0]] == 0 {
			initial = at(low, g.rows[0]-i) + 1
		}
		k, threshold := g.wallFrom(low, i, w, initial)
		if threshold > 0 {
			if err := candidate(k - i); err != nil {
				return nil, err
			}
		}
		for _, r := range g.donors {
			if high[r] < threshold {
				break
			}
			w.MappedPositions++
			if w.MappedPositions+w.RowChecks > transferBudget {
				return nil, errLookahead
			}
			j := r
			if threshold > 0 {
				if r == i {
					continue
				}
				j = k - r
			}
			if err := candidate(j); err != nil {
				return nil, err
			}
		}
	}
	slices.SortFunc(pool, func(a, b move) int {
		return cmp.Or(cmp.Compare(a.j, b.j), cmp.Compare(a.i, b.i), cmp.Compare(a.s, b.s))
	})
	return pool, nil
}

// Apply 2 x*d + d*d. Only the final coefficient is compared.
func update(z []uint64, x []int, m move) {
	up, dn := z[m.i:m.i+len(x)], z[m.j:m.j+len(x)]
	step := uint64(m.s) * 2
	for i, v := range x {
		tick := step * uint64(v)
		up[i] += tick
		dn[i] -= tick
	}
	ss := uint64(m.s) * uint64(m.s)
	z[2*m.i] += ss
	z[2*m.j] += ss
	z[m.i+m.j] -= 2 * ss
}

// Merge bounds without retaining an entire convolution per branch.
// Compact the candidate slice in order. A disallowed first peak must
// not enter the search, even through its pooled bounds.
func envelope(x []int, c []uint64, moves []move, lower, terminal uint64) ([]move, []int, []int, []uint64, []uint64) {
	kept := moves[:0]
	peaks := make([]uint64, 0, len(moves))
	low, high := slices.Clone(x), slices.Clone(x)
	buf, gaps := make([]uint64, len(c)), make([]uint64, len(c))
	for _, u := range moves {
		copy(buf, c)
		update(buf, x, u)
		p := slices.Max(buf)
		if p < lower {
			continue
		}
		kept = append(kept, u)
		peaks = append(peaks, p)
		low[u.j] = min(low[u.j], x[u.j]-u.s)
		high[u.i] = max(high[u.i], x[u.i]+u.s)
		ceiling := p
		if terminal != 0 {
			ceiling = terminal
		}
		for k, v := range buf {
			// Above the terminal ceiling a decrease is necessary.
			// Relax the negative gap to zero here; screen the actual
			// row against the terminal ceiling on each real path.
			gaps[k] = max(gaps[k], ceiling-min(ceiling, v))
		}
	}
	// The original height need not occur after a restricted move. In particular,
	// a forced large transfer can otherwise create an enormous fictitious
	// second pool. Only a donor or recipient common to every retained
	// branch can have its original height outside the true range.
	if lower > 0 && len(kept) > 0 {
		common := kept[0]
		for _, u := range kept[1:] {
			if common.j != u.j {
				common.j = -1
			}
			if common.i != u.i {
				common.i = -1
			}
			common.s = min(common.s, u.s)
		}
		if common.j >= 0 {
			high[common.j] = x[common.j] - common.s
		}
		if common.i >= 0 {
			low[common.i] = x[common.i] + common.s
		}
	}
	return kept, low, high, gaps, peaks
}
