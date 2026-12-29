package n2grid

import (
	"cmp"
	"slices"
	"sort"
)

// credit is a lower bound on checks the original scan would have made
// minus what we actually spent. It starts at zero, never raises the
// budget, and pays even for unhelpful probes followed by a full scan.
type shortCut struct {
	plans                  [2]stepIndex
	start                  int
	floor, reserve, credit uint64
}

func (g searchGrid) shortCut(front int) *shortCut {
	if len(g.donors) < 2 || g.x[g.donors[0]] == g.x[g.donors[1]] {
		return nil
	}
	end := func(height int) int {
		return sort.Search(front, func(t int) bool { return g.gap[g.rows[t]] > uint64(2*height+1) })
	}
	// Every pair admitting step one off the cross row must visit
	// the first K rows in the original scan, except at most i+j.
	k, start := end(g.x[g.donors[0]]), end(g.x[g.donors[1]])
	if k-start <= 2 {
		return nil
	}
	c := &shortCut{plans: [2]stepIndex{g.stepPlan(1), g.stepPlan(2)}, start: start, floor: uint64(k - 1)}
	// Building each list and testing all its entries costs at most twice
	// its construction charge, even on the first donor of a recipient.
	c.reserve = 2 * (c.plans[0].cost() + c.plans[1].cost())
	if c.reserve >= c.floor {
		return nil
	}
	return c
}

// Return done=true only when the entire non-cross prefix is settled.
func (c *shortCut) probe(g searchGrid, rows []int, i, j, limit int, w *TransferWork, budget *uint64) (int, bool, error) {
	if c.credit < c.reserve {
		n, err := g.tighten(rows[:c.start], i, j, limit, w, *budget)
		if err != nil || n == 0 {
			return n, true, err
		}
		if n > 1 {
			n, err = g.tighten(rows[c.start:], i, j, n, w, *budget)
			return n, false, err
		}
		// At step one every remaining gap exceeds twice the second
		// tallest height plus one. Only the tallest shift could bind.
		// The old scan still has at least two non-cross rows to visit
		// unless rejected, and even a rejection costs it at least one.
		n, err = g.tighten([]int{i + g.donors[0]}, i, j, 1, w, *budget)
		if n > 0 && err == nil {
			c.credit += c.floor - uint64(c.start) - 1
		}
		return n, true, err
	}
	before := w.SmallStepProbes + w.RowChecks
	for t := 0; t < min(2, limit); t++ {
		ok, err := c.plans[t].admits(g, i, j, w, budget)
		if err != nil {
			return 0, false, err
		}
		if !ok {
			limit = t
			break
		}
	}
	c.credit -= w.SmallStepProbes + w.RowChecks - before
	if limit <= 2 {
		if limit > 0 {
			c.credit += c.floor
		}
		return limit, true, nil
	}
	n, err := g.tighten(rows, i, j, limit, w, *budget)
	return n, false, err
}

// For fixed recipient i and step s, even before subtracting the donor,
// row k can bind only if 2*s*x[k-i] + [k=2i]*s*s >= gap[k]. The donor
// diagonal does not invalidate this bound: s <= x[j]. Ignore the cross
// row here and only here; it is tested by crossSteps as usual.
type stepRow struct {
	k, margin int
}

type stepIndex struct {
	s, near, tall int
	potential     uint64
	ready         int // recipient + 1; keep only one recipient's list
	rows          []stepRow
}

func (z *stepIndex) cost() uint64 { return uint64(z.near + z.tall + 1) }

// Count potential row/cell intersections and find a cheap way to list
// them: nearest rows plus the tallest cells that can reach any later gap.
// All zero-gap rows belong to the prefix, even off the support.
func (g searchGrid) stepPlan(s int) stepIndex {
	plan := stepIndex{s: s, near: len(g.rows)}
	tall := len(g.donors)
	for a, k := range g.rows {
		gap := g.gap[k]
		for tall > 0 && uint64(2*s*g.x[g.donors[tall-1]]) < gap {
			tall--
		}
		plan.potential += uint64(tall)
		if gap > 0 && a+tall < plan.near+plan.tall {
			plan.near, plan.tall = a, tall
		}
		if tall == 0 {
			break
		}
	}
	return plan
}

func (z *stepIndex) prepare(g searchGrid, i int) {
	z.ready = i + 1
	z.rows = z.rows[:0]
	add := func(k int) {
		rise := 2 * z.s * g.at(k-i)
		if k == 2*i {
			rise += z.s * z.s
		}
		if uint64(rise) >= g.gap[k] {
			z.rows = append(z.rows, stepRow{k, rise - int(g.gap[k])})
		}
	}
	// Handle the potentially extra diagonal once, not through the height cutoff.
	add(2 * i)
	for _, k := range g.rows[:z.near] {
		if k != 2*i {
			add(k)
		}
	}
	for _, l := range g.donors[:z.tall] {
		if l != i && g.byGap(i+l, g.rows[z.near]) >= 0 {
			add(i + l)
		}
	}
	slices.SortFunc(z.rows, func(a, b stepRow) int { return cmp.Or(cmp.Compare(b.margin, a.margin), cmp.Compare(a.k, b.k)) })
}

// Non-cross feasibility is a prefix. If 1 or 2 fails, the previous
// integer is the exact upper bound. If both pass and larger steps are
// possible the caller must still solve all the original constraints.
func (z *stepIndex) admits(g searchGrid, i, j int, w *TransferWork, budget *uint64) (bool, error) {
	if z.ready != i+1 {
		cost := z.cost()
		if w.MappedPositions+w.RowChecks+cost > *budget {
			return false, errTooWide
		}
		*budget -= cost
		w.SmallStepProbes += cost
		z.prepare(g, i)
	}
	for _, r := range z.rows {
		if r.k == i+j {
			continue
		}
		w.RowChecks++
		if w.MappedPositions+w.RowChecks > *budget {
			return false, errTooWide
		}
		loss := 2 * z.s * g.at(r.k-j)
		if r.k == 2*j {
			loss -= z.s * z.s
		}
		if loss <= r.margin {
			return false, nil
		}
	}
	return true, nil
}
