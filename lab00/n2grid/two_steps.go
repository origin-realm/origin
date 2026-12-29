package n2grid

import (
	"cmp"
	"errors"
	"slices"
)

// TwoSteps is an optimum over paths of exactly two strict decreases.
// Null Best means that no such path exists, not that the first step failed.
type TwoSteps struct {
	Schema               string      `json:"schema"`
	Complete             bool        `json:"complete"`
	InputSHA             string      `json:"input_sha256"`
	N                    int         `json:"n"`
	Peak                 uint64      `json:"peak,string"`
	FirstMoves           int         `json:"first_moves"`
	ContinuingFirstMoves int         `json:"continuing_first_moves"`
	Paths                int         `json:"strict_paths"`
	BestFirst            *Transfer   `json:"best_first"`
	BestFirstCount       int         `json:"best_first_count"`
	BestFromGreedy       *Descent    `json:"best_from_greedy"`
	Best                 *Descent    `json:"best"`
	BestCount            int         `json:"best_count"`
	Work                 TwoStepWork `json:"work"`
}

// Descent records both actions, the associated intermediate and final
// vector digests, and the earliest maximum and its multiplicity at the end.
type Descent struct {
	First      Transfer `json:"first"`
	Second     Transfer `json:"second"`
	FirstIndex int      `json:"final_first_peak_index"`
	Ties       int      `json:"final_peak_ties"`
}

// TwoStepWork separates search costs from final scoring. All counters
// here are bounded below 2^53 by the solver's limits.
type TwoStepWork struct {
	SparseStream     bool   `json:"sparse_stream,omitempty"`
	Method           string `json:"method"`
	Mapped           uint64 `json:"mapped_positions"`
	Narrowed         uint64 `json:"constraint_checks"`
	SecondCandidates int    `json:"second_candidates"`
	ScreenRows       int64  `json:"screen_rows"`
	Scored           int    `json:"scored_paths"`
	Moves            int64  `json:"distinct_moves"`
	Groups           int64  `json:"shapes"`
	Probes           int64  `json:"index_probes"`
	Indexed          int64  `json:"indexed_rows"`
	WitnessRows      int64  `json:"bound_rows"`
	Evaluated        int64  `json:"final_rows"`
	Fallback         bool   `json:"prefix_fallback"`
}

// ReadTwoSteps uses the same input contract as ReadTransfers.
func ReadTwoSteps(root, relative, pin, method string) (*TwoSteps, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, err
	}
	return SolveTwoStepsBytes(raw, pin, method)
}

// ReadTwoStepsWithGrid also retains the verified best terminal vector.
// A complete search with no two-step descent returns a nil vector.
func ReadTwoStepsWithGrid(root, relative, pin, method string) (*TwoSteps, []byte, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	var grid []byte
	report, err := solveTwoSteps(raw, pin, method, firstPeakRule{}, func(x []int) { grid = transferBytes(x) })
	if err != nil {
		return nil, nil, err
	}
	return report, grid, nil
}

// SolveTwoStepsBytes generates the moves from one raw grid. The reference
// method "prefix" and the default "indexed" differ only in terminal scoring.
func SolveTwoStepsBytes(raw []byte, pin, method string) (*TwoSteps, error) {
	return solveTwoSteps(raw, pin, method, firstPeakRule{}, nil)
}

type firstPeakRule struct {
	flat    bool
	minRise uint64
	maxRise uint64
}

func solveTwoSteps(raw []byte, pin, method string, rule firstPeakRule, keep func([]int)) (*TwoSteps, error) {
	if method == "" {
		method = "indexed"
	}
	if method != "indexed" && method != "prefix" {
		return nil, errors.New("invalid two-step method")
	}
	x, digest, err := decodeTransfers(raw, pin)
	if err != nil {
		return nil, err
	}
	out := &TwoSteps{Schema: "0x00.autoconv.two-steps.u24le.v1", N: len(x), InputSHA: digest}
	out.Work.Method = method
	if slices.Max(x) > 0 {
		if err = out.solve(x, rule, keep); err != nil {
			if err != errLookahead || rule.maxRise != 0 || !streamable(x) {
				return nil, err
			}
			out = &TwoSteps{Schema: out.Schema, N: len(x), Peak: out.Peak, InputSHA: digest, Work: TwoStepWork{Method: method}}
			if err = out.stream(x, rule.flat, keep); err != nil {
				return nil, err
			}
		}
	}
	out.Complete = true
	return out, nil
}

func (out *TwoSteps) solve(x []int, rule firstPeakRule, keep func([]int)) error {
	c, err := transferSquare(x)
	if err != nil {
		return err
	}
	out.Peak = slices.Max(c)
	var lower, extra, terminal, band uint64
	if rule.flat {
		// delta < gap+1 permits equality.
		lower, extra, band = out.Peak, 1, 1
	} else if rule.maxRise != 0 {
		// Clamp before adding one. Even the maximum u24le coefficient
		// 65536*(2^24-1)^2 leaves room for the strict comparison.
		limit := uint64(len(x)) * transferHeight * transferHeight
		upperRise := min(rule.maxRise, limit-out.Peak)
		if upperRise < rule.minRise {
			return nil
		}
		lower, extra = out.Peak+rule.minRise, upperRise+1
		band = upperRise - rule.minRise + 1
		terminal = out.Peak
	}
	gap := make([]uint64, len(c))
	for k, v := range c {
		gap[k] = out.Peak - v + extra
	}
	var w TransferWork
	first, err := candidates(x, x, gap, min(2048, (1<<25)/len(x)), len(c), &w, band)
	out.Work.Mapped, out.Work.Narrowed = w.MappedPositions, w.RowChecks
	if err != nil || len(first) == 0 {
		return err
	}
	first, low, high, slack, peaks := envelope(x, c, first, lower, terminal)
	out.FirstMoves = len(first)
	if len(first) == 0 {
		return nil
	}
	greedy, minimum := 0, slices.Min(peaks)
	for a, p := range peaks {
		if p < lower || p >= out.Peak+extra {
			return errors.New("invalid descent prefix")
		}
		if p == minimum {
			if out.BestFirstCount == 0 {
				greedy = a
			}
			out.BestFirstCount++
		}
	}
	second, err := candidates(low, high, slack, min(1<<18, (1<<24)/len(first)), 2048, &w, 0)
	if err != nil {
		return err
	}
	out.Work.Mapped, out.Work.Narrowed = w.MappedPositions, w.RowChecks
	out.Work.SecondCandidates = len(second)
	ceilings := peaks
	if terminal != 0 {
		ceilings = make([]uint64, len(first))
		for i := range ceilings {
			ceilings[i] = terminal
		}
	}
	paths, parents, err := screen(x, c, first, second, ceilings, &out.Work)
	if err != nil {
		return err
	}
	out.Work.Scored = len(paths)
	var scores []result
	if len(paths) > 0 {
		if out.Work.Method == "prefix" {
			scores = reusePrefix(x, c, paths, &out.Work)
		} else {
			scores = indexed(x, c, paths, &out.Work)
		}
	}
	// Candidates are lexicographically ordered by donor, recipient and
	// amount at each step. Keep the first minimum, counting all ties.
	best, greedyPath, previous := -1, -1, -1
	for i, r := range scores {
		p := peaks[parents[i]]
		if r.peak >= ceilings[parents[i]] {
			continue
		}
		out.Paths++
		if previous != parents[i] {
			out.ContinuingFirstMoves++
			previous = parents[i]
		}
		if best < 0 || r.peak < scores[best].peak {
			best = i
			out.BestCount = 0
		}
		if r.peak == scores[best].peak {
			out.BestCount++
		}
		if p == minimum && (greedyPath < 0 || r.peak < scores[greedyPath].peak) {
			greedyPath = i
		}
	}
	if lower == 0 {
		out.BestFirst, _, err = verifyMove(slices.Clone(x), first[greedy], minimum)
		if err != nil {
			return err
		}
	}
	verified := func(index int) (*Descent, error) {
		if index < 0 {
			return nil, nil
		}
		y := slices.Clone(x)
		a, _, err := verifyMove(y, paths[index][0], peaks[parents[index]])
		if err != nil {
			return nil, err
		}
		b, r, err := verifyMove(y, paths[index][1], scores[index].peak)
		if err != nil {
			return nil, err
		}
		if r != scores[index] {
			return nil, errors.New("inconsistent terminal maximum")
		}
		if keep != nil && index == best {
			keep(y)
		}
		return &Descent{First: *a, Second: *b, FirstIndex: r.first, Ties: r.count}, nil
	}
	out.Best, err = verified(best)
	if err != nil {
		return err
	}
	if lower != 0 {
		return nil
	}
	if best == greedyPath {
		out.BestFromGreedy = out.Best
		return nil
	}
	out.BestFromGreedy, err = verified(greedyPath)
	return err
}

// Discard only demonstrably illegal or non-improving pairs. Surviving
// these sampled rows is never counted as a win without a full score.
func screen(x []int, c []uint64, first, second []move, ceilings []uint64, w *TwoStepWork) ([]pair, []int, error) {
	if len(second) == 0 {
		return nil, nil, nil
	}
	rows := make([]int, len(c))
	for k := range rows {
		rows[k] = k
	}
	slices.SortFunc(rows, func(i, j int) int { return cmp.Or(cmp.Compare(c[j], c[i]), cmp.Compare(i, j)) })
	rows = rows[:min(1024, len(rows))]
	buf, y := make([]uint64, len(c)), make([]int, len(x))
	var paths []pair
	var parents []int
	for a, u := range first {
		copy(buf, c)
		update(buf, x, u)
		copy(y, x)
		y[u.i] += u.s
		y[u.j] -= u.s
	next:
		for _, v := range second {
			p := pair{u, v}
			if !p.valid(x) {
				continue
			}
			for _, k := range rows {
				w.ScreenRows++
				if w.ScreenRows+int64(w.Mapped+w.Narrowed) > transferBudget {
					return nil, nil, errLookahead
				}
				d := twice(y, v, k)
				ss := int64(v.s) * int64(v.s)
				if k == v.i+v.j {
					d -= 2 * ss
				} else if k == 2*v.i || k == 2*v.j {
					d += ss
				}
				// Unsigned modular addition gives the exact final
				// coefficient: a legal grid's row is in [0, 2^64).
				if buf[k]+uint64(d) >= ceilings[a] {
					continue next
				}
			}
			if len(paths) >= 1<<17 {
				return nil, nil, errLookahead
			}
			paths = append(paths, p)
			parents = append(parents, a)
		}
	}
	return paths, parents, nil
}

// Rebuild each reported vector on a private copy and independently
// recompute its full NTT/CRT square before returning the recommendation.
func verifyMove(x []int, u move, expected uint64) (*Transfer, result, error) {
	if u.s < 1 || u.i == u.j || x[u.j] < u.s || transferHeight-x[u.i] < u.s {
		return nil, result{}, errors.New("illegal move")
	}
	x[u.j] -= u.s
	x[u.i] += u.s
	c, err := transferSquare(x)
	if err != nil {
		return nil, result{}, err
	}
	var r result
	for k, v := range c {
		r.put(k, v)
	}
	if r.peak != expected {
		return nil, result{}, errors.New("inconsistent transfer peak")
	}
	return &Transfer{Donor: u.j, Recipient: u.i, Amount: u.s, NewPeak: r.peak, NewInputSHA: transferSHA(x)}, r, nil
}
