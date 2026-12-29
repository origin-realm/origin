package n2grid

import "sort"

const (
	signatureRowLimit   = 16
	signatureClassLimit = 128
	signatureMinimumN   = 16_384
)

type transferSignature struct {
	height, diagonal int
	against          [signatureRowLimit]int
}

type signatureClass struct {
	height    int
	positions []int
}

type signaturePair struct {
	noncrossLimit int
	exceptions    uint64
}

// signaturePlan is built without modifying the old path's state. Methods
// below use the same non-cross row and cross-interval solvers as that path.
type signaturePlan struct {
	rows    []int
	rise    uint64
	classes []signatureClass
	classOf []int
	pairs   []signaturePair
	work    TransferWork
	example *Transfer
}

// Select using only input shape and a safe upper bound against the fixed
// public budget. No declined plan has built classes, mapped a reflected
// position, or checked a non-cross row. After selecting, spend the actual
// caller allowance and never fall back to another method.
func (g searchGrid) signatures(out *Transfers, ceiling, maxMove int, budget uint64) (bool, error) {
	n := len(g.x)
	if n < signatureMinimumN || maxMove == 0 {
		return false, nil
	}
	donors := len(g.donors)
	tallest := g.x[g.donors[0]]
	top := sort.Search(donors, func(j int) bool { return g.x[g.donors[j]] < tallest })
	// Below the maximum there is space for any positive donor, except itself.
	eligiblePairs := uint64(n-top)*uint64(donors) - uint64(donors-top)
	rise := g.maxRise(maxMove)
	k := 0
	for k < len(g.rows) && g.gap[g.rows[k]] <= rise {
		k++
		if k > signatureRowLimit {
			return false, nil
		}
	}
	rows := g.rows[:k]
	// Use the legal directions into below-maximum cells as a size
	// heuristic, not as a lower bound on the work of another method.
	if eligiblePairs/8 < signatureWorkBound(n, k, 1) {
		return false, nil
	}
	classes, compact := signatureClassBound(g.x, rows)
	if !compact {
		return false, nil
	}
	bound := signatureWorkBound(n, k, classes)
	if bound > transferBudget || eligiblePairs/8 < bound {
		return false, nil
	}
	if uint64(n)*uint64(k) > budget {
		return true, errTooWide
	}
	p := g.signatureClasses(rows, rise)
	if err := g.signaturePrefixes(p, ceiling, budget); err != nil {
		return true, err
	}
	return true, g.signatureCounts(p, out, ceiling, budget)
}

// Consecutive cells' keys can differ only at an input height change,
// a reflected height change, or a diagonal endpoint. With r constant
// input runs the first two sources give r-1 and at most r-1+nonzero ends
// breaks per reflection, respectively. An even cross-grid row has one
// diagonal cell and contributes at most two further breaks. Counting
// them even when they overlap or fall outside the grid is conservative.
func signatureClassBound(x []int, rows []int) (int, bool) {
	bound := 1
	for _, k := range rows {
		if k%2 == 0 {
			bound += 2
		}
	}
	if x[0] != 0 {
		bound += len(rows)
	}
	if x[len(x)-1] != 0 {
		bound += len(rows)
	}
	for i := 1; i < len(x); i++ {
		if x[i] != x[i-1] {
			bound += 1 + len(rows)
			if bound > signatureClassLimit {
				return 0, false
			}
		}
	}
	return bound, true
}

// Setup maps n*k positions. Representing each class pair inspects at most
// (k+2)^2 positions and k constraints. Each of at most n*k cross mappings
// can then inspect at most k constraints.
func signatureWorkBound(n, k, classes int) uint64 {
	return uint64(n)*uint64(k)*uint64(2+k) +
		uint64(classes)*uint64(classes)*uint64((k+2)*(k+2)+k)
}

func (g searchGrid) signatureClasses(rows []int, rise uint64) *signaturePlan {
	p := &signaturePlan{rows: rows, rise: rise, classOf: make([]int, len(g.x))}
	ids := make(map[transferSignature]int)
	for i, h := range g.x {
		key := transferSignature{height: h}
		for a, k := range rows {
			key.against[a] = g.at(k - i)
			if k == 2*i {
				key.diagonal = a + 1
			}
			p.work.MappedPositions++
		}
		c, known := ids[key]
		if !known {
			c = len(p.classes)
			ids[key] = c
			p.classes = append(p.classes, signatureClass{height: h})
		}
		p.classOf[i] = c
		p.classes[c].positions = append(p.classes[c].positions, i)
	}
	p.pairs = make([]signaturePair, len(p.classes)*len(p.classes))
	return p
}

// A fixed cell has at most k cross partners and one forbidden self
// partner. If either class has more than k+1 positions, the first k+2
// already contain a non-cross partner for every cell of the other class.
// Otherwise this loop exhausts both classes.
func (g searchGrid) signatureRepresentative(p *signaturePlan, receivers, donors []int, budget uint64) (int, int, error) {
	for _, i := range receivers[:min(len(receivers), len(p.rows)+2)] {
		for _, j := range donors[:min(len(donors), len(p.rows)+2)] {
			if p.work.MappedPositions+p.work.RowChecks >= budget {
				return 0, 0, errTooWide
			}
			p.work.MappedPositions++
			if i != j && g.gap[i+j] > p.rise {
				return i, j, nil
			}
		}
	}
	return -1, -1, nil
}

// Legal pair multiplicity ignores exceptional crossings, which are
// subtracted explicitly after the class pairs' prefixes are established.
func signatureMultiplicity(receivers, donors signatureClass, same bool) uint64 {
	count := uint64(len(receivers.positions)) * uint64(len(donors.positions))
	if same {
		count -= uint64(len(receivers.positions))
	}
	return count
}

func (g searchGrid) signaturePrefixes(p *signaturePlan, ceiling int, budget uint64) error {
	for a, receivers := range p.classes {
		for b, donors := range p.classes {
			maxStep := min(ceiling-receivers.height, donors.height)
			if maxStep == 0 || signatureMultiplicity(receivers, donors, a == b) == 0 {
				continue
			}
			i, j, err := g.signatureRepresentative(p, receivers.positions, donors.positions, budget)
			if err != nil {
				return err
			}
			if i < 0 {
				continue
			}
			limit, err := g.tighten(p.rows, i, j, maxStep, &p.work, budget)
			if err != nil {
				return err
			}
			p.pairs[a*len(p.classes)+b].noncrossLimit = limit
			if limit > 0 && p.example == nil {
				p.example = &Transfer{Recipient: i, Donor: j, Amount: 1}
			}
		}
	}
	return nil
}

func (g searchGrid) signatureCounts(p *signaturePlan, out *Transfers, ceiling int, budget uint64) error {
	w := &p.work
	if w.MappedPositions+w.RowChecks > budget {
		return errTooWide
	}
	out.Example = p.example
	for i, h := range g.x {
		space := ceiling - h
		if space == 0 {
			continue
		}
		for _, k := range p.rows {
			j := k - i
			w.MappedPositions++
			if w.MappedPositions+w.RowChecks > budget {
				return errTooWide
			}
			maxStep := min(space, g.at(j))
			if i == j || maxStep == 0 {
				continue
			}
			pair := &p.pairs[p.classOf[i]*len(p.classes)+p.classOf[j]]
			pair.exceptions++
			w.ExceptionalPairs++
			w.CheckedPairs++
			limit, err := g.tighten(p.rows, i, j, maxStep, w, budget)
			if err != nil {
				return err
			}
			if limit == 0 {
				continue
			}
			w.CrossChecks++
			count, first := crossSteps(g.x[j]-h, g.gap[k], limit)
			if count == 0 {
				continue
			}
			out.ImprovingPairs++
			out.ImprovingTriples += uint64(count)
			if first == 1 {
				out.UnitImproving++
			}
			if out.Example == nil || (out.Example.Amount == 1 && first > 1) {
				out.Example = &Transfer{Recipient: i, Donor: j, Amount: first}
			}
		}
	}
	for a, receivers := range p.classes {
		for b, donors := range p.classes {
			maxStep := min(ceiling-receivers.height, donors.height)
			if maxStep == 0 {
				continue
			}
			pair := p.pairs[a*len(p.classes)+b]
			count := signatureMultiplicity(receivers, donors, a == b) - pair.exceptions
			w.GroupedPairs += count
			w.GroupedTriples += count * uint64(maxStep)
			if pair.noncrossLimit > 0 {
				out.ImprovingPairs += count
				out.UnitImproving += count
				out.ImprovingTriples += count * uint64(pair.noncrossLimit)
			}
		}
	}
	out.Work = *w
	return nil
}
