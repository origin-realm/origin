package n2grid

// An overflowing first pool need not mean a wide target band. Earlier moves
// were appended in contiguous donor/recipient runs, in increasing amount;
// the last amount is a sufficient upper bound even if the cross row
// disallowed a tail. Rebuild each run once, keeping only in-band moves.
func (g searchGrid) compactPeakBand(pool []move, capacity int, w *TransferWork, band uint64) ([]move, error) {
	// Each output run is a subset of the corresponding input run, so
	// its last write cannot reach the next unread direction.
	exact := pool[:0]
	for k, u := range pool {
		if k+1 < len(pool) && pool[k+1].i == u.i && pool[k+1].j == u.j {
			continue
		}
		var err error
		exact, err = g.appendPeakBand(exact, u, capacity, w, band)
		if err != nil {
			return nil, err
		}
	}
	return exact, nil
}

// u.s bounds the admitted non-cross prefix. Excluding smaller peaks gives
// a (possibly empty) shorter prefix. Subtract the excluded amounts before
// expanding either admitted cross interval.
func (g searchGrid) appendPeakBand(pool []move, u move, capacity int, w *TransferWork, band uint64) ([]move, error) {
	limit, err := g.tighten(g.rows, u.i, u.j, u.s, w, transferBudget)
	if err != nil {
		return nil, err
	}
	d, gap := g.x[u.j]-g.x[u.i], g.gap[u.i+u.j]
	a, b := crossIntervals(d, gap+band, u.s)
	// Within [1,limit], the forbidden lower-peak cross interval is the
	// complement of [1,left] union [right,limit]. Beyond limit, every
	// amount fails a lower-peak non-cross test. These ranges are disjoint.
	left, right := 0, 1
	if limit != 0 {
		left, right = crossIntervals(d, gap, limit)
	}
	for _, allowed := range [2][2]int{{1, a}, {b, u.s}} {
		for _, retained := range [2][2]int{{left + 1, right - 1}, {limit + 1, u.s}} {
			lo, hi := max(allowed[0], retained[0]), min(allowed[1], retained[1])
			if hi < lo {
				continue
			}
			if hi-lo+1 > capacity-len(pool) {
				return nil, errLookahead
			}
			for s := lo; s <= hi; s++ {
				pool = append(pool, move{u.j, u.i, s})
			}
		}
	}
	return pool, nil
}
