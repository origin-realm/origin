package n2grid

import (
	"errors"
	"slices"
	"sort"
)

// Certify exhaustion before replacing the ordinary search. We need
// distinct pairs with capacity >=3 where amounts 1 and 2 pass every
// non-cross test. Even with a short-cut credit the old algorithm must
// then reach every common-prefix row with gap <= maxRise(2), except
// possibly the cross: its running upper bound cannot fall below two.
// Select once against the production limit, not the execution allowance.
// A larger allowance may continue the same work, never change the plan.
func (g searchGrid) forcedFullScans(p peakIndex, front, ceiling int) (uint64, bool) {
	if p.first != p.last || len(g.rows) < 2 || g.gap[g.rows[1]] <= 4 {
		return 0, false
	}
	k := sort.Search(front, func(t int) bool { return g.gap[g.rows[t]] > g.maxRise(2) })
	if k < 2 || uint64(k-1)*uint64(len(p.positions))*uint64(len(g.x)) <= transferBudget {
		return 0, false
	}
	var heights []int
	for _, r := range p.positions {
		j := p.first - r
		if 2*j != p.first && g.x[j] >= 3 {
			heights = append(heights, g.x[r])
		}
	}
	var forced, probes uint64
	next := g.gap[g.rows[1]]
	// A non-peak can rise by at most 4*x[l]+4 for s<=2. Walk the
	// tallest shifts only, with a linear cap on this planning pass.
look:
	for i, h := range g.x {
		if 2*i == p.first || ceiling-h < 3 {
			continue
		}
		b := g.at(p.first - i)
		size := sort.Search(len(heights), func(a int) bool { return heights[a] <= b })
		if size <= 1 {
			continue
		}
		for _, l := range g.donors {
			probes++
			if probes > uint64(len(g.rows)) {
				return 0, false
			}
			bound := uint64(4*g.x[l] + 4)
			if bound < next {
				break
			}
			if i+l != p.first && bound >= g.gap[i+l] {
				continue look
			}
		}
		// At p, strict dominance certifies the ordinary rows. Both
		// diagonals were excluded. Deduct at most one reflected partner.
		forced += uint64(size-1) * uint64(k-1)
		if forced > transferBudget {
			return probes + uint64(len(p.positions)+i+1), true
		}
	}
	return 0, false
}

// These bands limit only the index, never the permitted amount.
const bandCount = 8

type peakBand struct {
	stepIndex
	order []int // p-j in descending x[p-j], capacity j >= s, excluding 2j=p
}

type bandSearch struct {
	searchGrid
	out        *Transfers
	budget     uint64
	rowsByStep [bandCount]peakBand
}

func (g searchGrid) peakBands(out *Transfers, peak peakIndex, ceiling int, budget uint64) error {
	q := bandSearch{searchGrid: g, out: out, budget: budget}
	w := &out.Work
	w.MappedPositions += uint64(bandCount * len(peak.positions))
	if w.MappedPositions > budget {
		return errTooWide
	}
	for t := range q.rowsByStep {
		b := &q.rowsByStep[t]
		b.stepIndex = g.stepPlan(t + 1)
		for _, r := range peak.positions {
			j := peak.first - r
			if 2*j != peak.first && g.x[j] >= b.s {
				b.order = append(b.order, r)
			}
		}
	}
	// All directions resolved by a group threshold, except those
	// explicitly visited below. Never count their legal mass twice.
	w.GroupedPairs, w.GroupedTriples = out.LegalPairs, out.LegalTriples
	for i, h := range g.x {
		if h == ceiling {
			continue
		}
		if err := q.recipient(i, ceiling-h); err != nil {
			return err
		}
	}
	return nil
}

func (q *bandSearch) band(i, t int) (*peakBand, error) {
	b := &q.rowsByStep[t]
	if b.ready != i+1 {
		w := &q.out.Work
		cost := b.cost()
		if cost+w.RowChecks+w.MappedPositions > q.budget {
			return nil, errTooWide
		}
		q.budget -= cost
		w.SmallStepProbes += cost
		b.prepare(q.searchGrid, i)
		// The peak has its own exact inequality below.
		b.rows = slices.DeleteFunc(b.rows, func(r stepRow) bool { return r.k == q.out.FirstPeak })
	}
	return b, nil
}

// Until the first amount with a potentially binding non-peak row,
// queries against the sorted reflected heights count all ordinary wins.
// The peak's cross donor and the central donor are always separate.
func (q *bandSearch) recipient(i, space int) error {
	out := q.out
	p, w := out.FirstPeak, &out.Work
	reflected := q.at(p - i)
	safe := 0
	var barrier stepRow
	var order []int
	for t := range min(space, bandCount) {
		b, err := q.band(i, t)
		if err != nil {
			return err
		}
		threshold := reflected
		if 2*i == p {
			threshold += b.s / 2
		}
		w.WallRows++
		num := sort.Search(len(b.order), func(a int) bool { return q.x[b.order[a]] <= threshold })
		order = b.order[:num]
		if len(b.rows) > 0 {
			barrier = b.rows[0]
			break
		}
		safe++
		// j=p-i would be in the prefix iff it has capacity s
		// and its reflected height x[i] clears the threshold.
		if reflected >= safe && q.x[i] > threshold {
			num--
		}
		out.ImprovingTriples += uint64(num)
		if safe == 1 && num > 0 {
			out.UnitImproving += uint64(num)
			out.ImprovingPairs += uint64(num)
			if out.Example == nil {
				r := order[0]
				if r == i {
					r = order[1]
				}
				out.Example = &Transfer{Donor: p - r, Recipient: i, Amount: 1}
			}
		}
	}
	w.MappedPositions++
	if err := q.check(i, p-i, space, 0); err != nil {
		return err
	}
	if p%2 == 0 && 2*i != p {
		if err := q.check(i, p/2, space, 0); err != nil {
			return err
		}
	}
	if safe == space {
		return nil
	}

	// Any longer non-cross prefix still has to pass at s=safe+1.
	// Invert the shorter necessary list and explicitly visit its cross.
	ordinary := func(j int) error {
		if j == p-i || 2*j == p {
			return nil
		}
		return q.check(i, j, space, safe)
	}
	k := p
	if safe < bandCount {
		// At this wall the withdrawal needs to remove strictly
		// more than the margin. Ignoring the positive 2j correction
		// only weakens this necessary condition.
		need := barrier.margin/(2*(safe+1)) + 1
		w.WallRows++
		w.NonPeakWallRows++
		n := sort.Search(len(q.donors), func(a int) bool { return q.x[q.donors[a]] < need })
		if n < len(order) {
			w.NonPeakInversions++
			k, order = barrier.k, q.donors[:n]
			w.MappedPositions++
			before := w.CheckedPairs
			if err := ordinary(k - i); err != nil {
				return err
			}
			// Count an extra cross only when it needed a distinct
			// explicit check (not a centre, self or covered direction).
			if w.CheckedPairs != before {
				w.ExceptionalPairs++
				w.NonPeakExceptions++
			}
		}
	}
	// At the band cap the last peak list is still necessary for s>cap.
	// Include skipped duplicate and out-of-range inverse positions.
	w.MappedPositions += uint64(len(order))
	if w.MappedPositions+w.RowChecks > q.budget {
		return errTooWide
	}
	for _, l := range order {
		if l != i {
			if err := ordinary(k - l); err != nil {
				return err
			}
		}
	}
	return nil
}

// covered is a known winning prefix for this ordinary direction only.
func (q *bandSearch) check(i, j, space, covered int) error {
	out := q.out
	w, p := &out.Work, out.FirstPeak
	if w.MappedPositions+w.RowChecks > q.budget {
		return errTooWide
	}
	legal := min(space, q.at(j))
	if i == j || legal <= covered {
		return nil
	}
	w.CheckedPairs++
	w.GroupedPairs--
	w.GroupedTriples -= uint64(legal)
	limit := legal
	if i+j == p {
		w.ExceptionalPairs++
	} else {
		w.RowChecks++
		if w.MappedPositions+w.RowChecks > q.budget {
			return errTooWide
		}
		d := q.at(p-j) - q.at(p-i)
		if d <= 0 {
			return nil
		}
		if 2*i == p || 2*j == p {
			limit = min(limit, 2*d-1)
		}
		if limit <= covered {
			return nil
		}
	}
	for t := covered; t < min(limit, bandCount); t++ {
		b, err := q.band(i, t)
		if err != nil {
			return err
		}
		ok, err := b.admits(q.searchGrid, i, j, w, &q.budget)
		if err != nil {
			return err
		}
		if !ok {
			limit = t
			break
		}
	}
	if limit > bandCount {
		var err error
		limit, err = q.tighten(q.rows, i, j, limit, w, q.budget)
		if err != nil {
			return err
		}
	}
	if limit < covered {
		return errors.New("inconsistent peak limit")
	}
	if limit == 0 {
		return nil
	}
	w.CrossChecks++
	count, first := crossSteps(q.x[j]-q.x[i], q.gap[i+j], limit)
	if covered > 0 {
		if count < covered {
			return errors.New("inconsistent grouped transfer")
		}
		out.ImprovingTriples += uint64(count - covered)
	} else if count > 0 {
		out.ImprovingTriples += uint64(count)
		out.ImprovingPairs++
		if first == 1 {
			out.UnitImproving++
		}
		if out.Example == nil || out.Example.Amount == 1 && first > 1 {
			out.Example = &Transfer{Donor: j, Recipient: i, Amount: first}
		}
	}
	return nil
}
