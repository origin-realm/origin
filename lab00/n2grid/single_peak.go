package n2grid

import (
	"cmp"
	"slices"
)

// singlePeak requires every other row to stay strictly below M. On the
// peak p, start with the linear rule: every step wins iff b[j] > b[i],
// b[t]=x[p-t]. Then correct the two quadratic cases, in disjoint O(n) sets.
func (g searchGrid) singlePeak(out *Transfers, ceiling int, mass, budget uint64) error {
	x, p, w := g.x, out.FirstPeak, &out.Work
	b := make([]int, len(x))
	order := make([]int, len(x))
	for i := range x {
		b[i] = g.at(p - i)
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int {
		return cmp.Or(cmp.Compare(b[j], b[i]), cmp.Compare(x[i], x[j]), cmp.Compare(i, j))
	})

	// min(x[j],H-x[i]) = x[j] - max(0,x[j]+x[i]-H). The subtracted
	// excess is symmetric. Over ALL unordered pairs it is half the loss
	// from the unrestricted ordered total. Only unequal b pairs pay it
	// once under the linear rule, so remove each equal-b block's share.
	excess := (uint64(len(x)-1)*mass - out.LegalTriples) / 2
	var donors, weight uint64
	donor := -1
	for len(order) > 0 {
		end := 1
		for end < len(order) && b[order[end]] == b[order[0]] {
			end++
		}
		block := order[:end]
		order = order[end:]
		var added, positive uint64
		for _, i := range block {
			out.ImprovingTriples += weight
			if x[i] < ceiling {
				out.ImprovingPairs += donors
				if donor >= 0 && out.Example == nil {
					out.Example = &Transfer{Donor: donor, Recipient: i, Amount: 1}
				}
			}
			added += uint64(x[i])
			if x[i] > 0 {
				positive++
			}
		}
		if positive > 0 {
			donor = block[len(block)-1]
		}
		donors += positive
		weight += added
		// Sorted ascending: either the shortest pays nothing with any
		// partner, or the tallest pays with all remaining partners.
		for len(block) > 1 {
			lo, hi := x[block[0]], x[block[len(block)-1]]
			if lo+hi <= ceiling {
				added -= uint64(lo)
				block = block[1:]
			} else {
				added -= uint64(hi)
				block = block[:len(block)-1]
				excess -= added - uint64(len(block))*uint64(ceiling-hi)
			}
		}
	}
	out.ImprovingTriples -= excess
	out.UnitImproving = out.ImprovingPairs

	// Partition the work counters by the final method, not by the
	// provisional linear sum. Explicit pairs are never counted as grouped.
	w.GroupedPairs, w.GroupedTriples = out.LegalPairs, out.LegalTriples
	explicit := func(i, j int) int {
		limit := min(g.at(j), ceiling-x[i])
		if i == j || limit == 0 {
			return 0
		}
		w.CheckedPairs++
		w.GroupedPairs--
		w.GroupedTriples -= uint64(limit)
		return limit
	}
	diagonal := func(i, j int) {
		if limit := explicit(i, j); limit > 0 {
			w.RowChecks++
			// s < 2*(b[j]-b[i]): step one survives every positive
			// difference, but some larger steps may have to be removed.
			if d := b[j] - b[i]; d > 0 {
				out.ImprovingTriples -= uint64(max(0, limit-(2*d-1)))
			}
		}
	}
	for i := range x {
		if p%2 == 0 && i != p/2 {
			diagonal(i, p/2)
			diagonal(p/2, i)
		}
		j := p - i
		w.MappedPositions++
		if w.MappedPositions+w.RowChecks > budget {
			return errTooWide
		}
		if limit := explicit(i, j); limit > 0 {
			w.ExceptionalPairs++
			w.CrossChecks++
			// On p=i+j, s > x[j]-x[i]. A negative difference
			// already won in full. Add the missing suffix otherwise.
			first := x[j] - x[i] + 1
			if first >= 1 && first <= limit {
				out.ImprovingTriples += uint64(limit - first + 1)
				out.ImprovingPairs++
				if first == 1 {
					out.UnitImproving++
				}
				if out.Example == nil || (out.Example.Amount == 1 && first > 1) {
					out.Example = &Transfer{Donor: j, Recipient: i, Amount: first}
				}
			}
		}
	}
	return nil
}
