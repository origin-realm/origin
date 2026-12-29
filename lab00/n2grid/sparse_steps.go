package n2grid

import (
	"cmp"
	"slices"
)

// Small, low-mass operands can have millions of lowering pairs but very
// few active rows. Do not retain their Cartesian product. The bounds also
// imply at most 256*127 moves per depth and < 2^30 ordered pairs.
func streamable(x []int) bool {
	if len(x) > 128 {
		return false
	}
	mass := 0
	for _, v := range x {
		mass += v
		if mass > 256 {
			return false
		}
	}
	return true
}

type descentStep struct {
	m    move
	peak uint64
}

func stepOrder(a, b descentStep) int {
	return cmp.Or(cmp.Compare(a.m.j, b.m.j), cmp.Compare(a.m.i, b.m.i), cmp.Compare(a.m.s, b.m.s))
}

// With s removed at j, write b = x - s e_j. For EVERY recipient
// (b+s e_i)^2 = b*b + 2s shift_i(b) + s^2 e_(2i).
// The added rows are nonnegative. The maximum is therefore the larger
// of the old maximum and the updated rows, even when an old maximum
// itself changes. Compute b*b once per donor/amount, not per recipient.
func streamSteps(x []int, ceiling uint64, equal bool, work *TwoStepWork, visit func(descentStep)) error {
	var indices [128]int
	n := 0
	for k, h := range x {
		if h != 0 {
			indices[n] = k
			n++
		}
	}
	active := indices[:n]
	var rows [255]int
	b := slices.Clone(x)
	for _, j := range active {
		for s := 1; s <= x[j]; s++ {
			work.Evaluated += int64(2*len(x) - 1 + n*n)
			if work.Evaluated > transferBudget {
				return errLookahead
			}
			b[j] = x[j] - s
			clear(rows[:2*len(x)-1])
			base := 0
			for _, u := range active {
				for _, v := range active {
					rows[u+v] += b[u] * b[v]
					base = max(base, rows[u+v])
				}
			}
			if base > int(ceiling) || !equal && base == int(ceiling) {
				continue
			}
			work.Evaluated += int64((len(x) - 1) * (n + 1))
			if work.Evaluated > transferBudget {
				return errLookahead
			}
			for i := range x {
				if i == j {
					continue
				}
				// The diagonal includes both the linear term and the new square.
				peak := max(base, rows[2*i]+s*(2*b[i]+s))
				for _, k := range active {
					peak = max(peak, rows[i+k]+2*s*b[k])
				}
				work.Scored++
				if peak < int(ceiling) && !equal || peak == int(ceiling) && equal {
					visit(descentStep{move{j, i, s}, uint64(peak)})
				}
			}
		}
		b[j] = x[j]
	}
	return nil
}

func (out *TwoSteps) stream(x []int, flat bool, keep func([]int)) error {
	var first []descentStep
	out.Work.SparseStream = true
	if err := streamSteps(x, out.Peak, flat, &out.Work, func(a descentStep) { first = append(first, a) }); err != nil {
		return err
	}
	slices.SortFunc(first, stepOrder)
	out.FirstMoves = len(first)
	if len(first) == 0 {
		return nil
	}
	greedy := first[0]
	for _, a := range first {
		if a.peak < greedy.peak {
			greedy = a
			out.BestFirstCount = 0
		}
		if a.peak == greedy.peak {
			out.BestFirstCount++
		}
	}
	type path struct{ a, b descentStep }
	var best, fromGreedy path
	y := slices.Clone(x)
	for _, a := range first {
		copy(y, x)
		y[a.m.j] -= a.m.s
		y[a.m.i] += a.m.s
		var local descentStep
		err := streamSteps(y, a.peak, false, &out.Work, func(b descentStep) {
			out.Paths++
			if local.peak == 0 || b.peak < local.peak || b.peak == local.peak && stepOrder(b, local) < 0 {
				local = b
			}
			if best.b.peak == 0 || b.peak < best.b.peak {
				best = path{a, b}
				out.BestCount = 0
			}
			if b.peak == best.b.peak {
				out.BestCount++
				if best.a == a && stepOrder(b, best.b) < 0 {
					best.b = b
				}
			}
		})
		if err != nil {
			return err
		}
		if local.peak == 0 {
			continue
		}
		out.ContinuingFirstMoves++
		if a.peak == greedy.peak && (fromGreedy.b.peak == 0 || local.peak < fromGreedy.b.peak) {
			fromGreedy = path{a, local}
		}
	}
	verify := func(p path, save bool) (*Descent, error) {
		if p.b.peak == 0 {
			return nil, nil
		}
		z := slices.Clone(x)
		a, _, err := verifyMove(z, p.a.m, p.a.peak)
		if err != nil {
			return nil, err
		}
		b, r, err := verifyMove(z, p.b.m, p.b.peak)
		if err != nil {
			return nil, err
		}
		if save && keep != nil {
			keep(z)
		}
		return &Descent{First: *a, Second: *b, FirstIndex: r.first, Ties: r.count}, nil
	}
	var err error
	if !flat {
		out.BestFirst, _, err = verifyMove(slices.Clone(x), greedy.m, greedy.peak)
		if err != nil {
			return err
		}
		out.BestFromGreedy, err = verify(fromGreedy, false)
		if err != nil {
			return err
		}
	}
	out.Best, err = verify(best, true)
	return err
}
