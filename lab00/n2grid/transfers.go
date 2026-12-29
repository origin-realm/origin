package n2grid

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"slices"
	"sort"

	"github.com/origin-realm/origin/lab00/evidencepath"
)

const (
	transferBins = 1 << 16
	// TransferInputByteLimit is shared by the file and browser readers.
	TransferInputByteLimit = 3 * transferBins
	transferHeight         = 1<<24 - 1
	transferBudget         = 600_000_000
)

// Transfers counts distinct ordered moves on the original, unnormalized grid.
// Decimal strings also preserve exact results in clients with binary64 JSON numbers.
type Transfers struct {
	Schema           string       `json:"schema"`
	Complete         bool         `json:"complete"`
	InputSHA         string       `json:"input_sha256"`
	N                int          `json:"n"`
	Peak             uint64       `json:"peak,string"`
	FirstPeak        int          `json:"first_peak_index"`
	PeakTies         int          `json:"peak_ties"`
	LegalPairs       uint64       `json:"legal_pairs,string"`
	LegalTriples     uint64       `json:"legal_triples,string"`
	ImprovingTriples uint64       `json:"improving_triples,string"`
	UnitImproving    uint64       `json:"unit_improving,string"`
	ImprovingPairs   uint64       `json:"improving_pairs,string"`
	Example          *Transfer    `json:"example"`
	Work             TransferWork `json:"work"`
}

// Transfer uses zero-based indices. NewPeak is from a fresh convolution.
type Transfer struct {
	Donor       int    `json:"donor"`
	Recipient   int    `json:"recipient"`
	Amount      int    `json:"amount"`
	NewPeak     uint64 `json:"new_peak,string"`
	NewInputSHA string `json:"new_input_sha256"`
}

// TransferWork distinguishes positions visited in an index from legal moves.
type TransferWork struct {
	NonPeakWallRows     uint64 `json:"nonpeak_wall_rows,string,omitempty"`
	NonPeakInversions   uint64 `json:"nonpeak_inversions,string,omitempty"`
	NonPeakExceptions   uint64 `json:"nonpeak_exceptions,string,omitempty"`
	SmallStepProbes     uint64 `json:"small_step_probes,string,omitempty"`
	GroupedPairs        uint64 `json:"grouped_pairs,string,omitempty"`
	GroupedTriples      uint64 `json:"grouped_triples,string,omitempty"`
	WallRows            uint64 `json:"wall_rows,string"`
	MappedPositions     uint64 `json:"mapped_positions,string"`
	ExceptionalPairs    uint64 `json:"exceptional_pairs,string"`
	CheckedPairs        uint64 `json:"checked_pairs,string"`
	WallExcludedPairs   uint64 `json:"wall_excluded_pairs,string"`
	WallExcludedTriples uint64 `json:"wall_excluded_triples,string"`
	RowChecks           uint64 `json:"row_checks,string"`
	CrossChecks         uint64 `json:"cross_checks,string"`
}

var errTooWide = errors.New("transfer search exceeds work limit; count incomplete")

// ReadTransfers reads one headerless u24le vector below a static evidence root.
// A supplied pin is the lowercase SHA-256 of the exact file, without a prefix.
func ReadTransfers(root, relative, pin string) (*Transfers, error) {
	b, err := readTransferFile(root, relative)
	if err != nil {
		return nil, err
	}
	return ReadTransfersBytes(b, pin)
}

func readTransferFile(root, relative string) ([]byte, error) {
	if !evidencepath.ValidRelative(relative) {
		return nil, errors.New("invalid transfer path")
	}
	path, fi, err := evidencepath.Resolve(root, relative)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size()%3 != 0 || fi.Size() > TransferInputByteLimit {
		return nil, errors.New("expected 1 to 65536 unsigned 24-bit heights")
	}
	return readExact(path, fi.Size())
}

// ReadTransfersBytes checks a stable snapshot of a headerless u24le vector.
// The optional pin has the same meaning as for ReadTransfers.
func ReadTransfersBytes(b []byte, pin string) (*Transfers, error) {
	x, digest, err := decodeTransfers(b, pin)
	if err != nil {
		return nil, err
	}
	result, err := countTransfers(x, transferHeight, transferBudget)
	if err != nil {
		return nil, err
	}
	result.InputSHA = digest
	return result, nil
}

func decodeTransfers(b []byte, pin string) ([]int, string, error) {
	if len(b) == 0 || len(b)%3 != 0 || len(b) > TransferInputByteLimit {
		return nil, "", errors.New("expected 1 to 65536 unsigned 24-bit heights")
	}
	sum := sha256.Sum256(b)
	digest := hex.EncodeToString(sum[:])
	if pin != "" && pin != digest {
		return nil, "", errors.New("transfer input digest mismatch")
	}
	x := make([]int, len(b)/3)
	for i := range x {
		x[i] = int(b[3*i]) | int(b[3*i+1])<<8 | int(b[3*i+2])<<16
	}
	return x, digest, nil
}

// Reuse the research NTT/CRT reconstruction, energy bound and mass check.
// n * H^2 < 2^64, even though individual coefficients need not fit int64.
func transferSquare(x []int) ([]uint64, error) {
	raw := make([]byte, 8*len(x))
	for i, a := range x {
		binary.LittleEndian.PutUint64(raw[8*i:], uint64(a))
	}
	c := make([]uint64, 0, 2*len(x)-1)
	_, err := score(raw, func(v *big.Int) { c = append(c, v.Uint64()) })
	return c, err
}

type searchGrid struct {
	x      []int
	gap    []uint64 // M-C[k], never cast to signed
	rows   []int    // in order of increasing gap
	donors []int    // positive cells, tallest first
}

func at(x []int, i int) int {
	if i < 0 || i >= len(x) {
		return 0
	}
	return x[i]
}

func (g searchGrid) at(i int) int { return at(g.x, i) }

func countTransfers(x []int, ceiling int, budget uint64) (*Transfers, error) {
	out := &Transfers{Schema: "0x00.autoconv.transfers.u24le.v1", N: len(x)}
	g := searchGrid{x: x}
	for i, h := range x {
		if h > 0 {
			g.donors = append(g.donors, i)
		}
	}
	if len(g.donors) == 0 {
		// No positive donor. The research score itself has a zero denominator.
		out.PeakTies = 2*len(x) - 1
		out.Complete = true
		return out, nil
	}
	c, err := transferSquare(x)
	if err != nil {
		return nil, err
	}
	out.Peak = slices.Max(c)
	g.gap = c
	g.rows = make([]int, len(c))
	for k, v := range c {
		g.rows[k] = k
		g.gap[k] = out.Peak - v
		if g.gap[k] == 0 {
			out.PeakTies++
		}
	}
	slices.SortFunc(g.rows, g.byGap)
	out.FirstPeak = g.rows[0]
	slices.SortFunc(g.donors, func(a, b int) int { return cmp.Or(cmp.Compare(x[b], x[a]), cmp.Compare(a, b)) })
	maxMove := uint64(min(x[g.donors[0]], ceiling-slices.Min(x)))
	// For each recipient sum min(x[j],space) in O(log n), excluding j=i.
	suffix := make([]uint64, len(g.donors)+1)
	for a := len(g.donors) - 1; a >= 0; a-- {
		suffix[a] = suffix[a+1] + uint64(x[g.donors[a]])
	}
	for _, h := range x {
		space := ceiling - h
		if space == 0 {
			continue
		}
		p := sort.Search(len(g.donors), func(t int) bool { return x[g.donors[t]] < space })
		out.LegalPairs += uint64(len(g.donors))
		if h > 0 {
			out.LegalPairs--
		}
		out.LegalTriples += uint64(p)*uint64(space) + suffix[p] - uint64(min(h, space))
	}
	// Equality can still produce a tie, which is not a strict improvement.
	if maxMove > 0 && len(g.rows) > 1 && g.gap[g.rows[1]] > g.maxRise(int(maxMove)) {
		if err := g.singlePeak(out, ceiling, suffix[0], budget); err != nil {
			return nil, err
		}
		return out.finish(x)
	}
	if grouped, err := g.signatures(out, ceiling, int(maxMove), budget); grouped || err != nil {
		if err != nil {
			return nil, err
		}
		return out.finish(x)
	}
	front := g.frontSize(out.PeakTies, maxMove)
	peaks := g.indexPeaks(out.PeakTies)
	if probes, ok := g.forcedFullScans(peaks, front, ceiling); ok {
		out.Work.SmallStepProbes = probes
		if probes > budget {
			return nil, errTooWide
		}
		if err := g.peakBands(out, peaks, ceiling, budget-probes); err != nil {
			return nil, err
		}
		return out.finish(x)
	}
	short := g.shortCut(front)
	w := &out.Work
	var checkedTriples uint64
	for i, h := range x {
		space := ceiling - h
		if space == 0 {
			continue
		}
		var tail []int // built only if a pair survives the common prefix
		useIndex := short != nil && w.RowChecks > short.plans[0].potential
		// j=k-i makes k the exceptional concave row. Check it separately,
		// exactly once, even when no ordinary donor can reach the wall.
		check := func(j int) error {
			if j == i || g.at(j) == 0 {
				return nil
			}
			maxStep := min(space, x[j])
			checkedTriples += uint64(maxStep)
			w.CheckedPairs++
			var limit int
			var err error
			var done bool
			if useIndex {
				limit, done, err = short.probe(g, g.rows[:front], i, j, maxStep, w, &budget)
			} else {
				limit, err = g.tighten(g.rows[:front], i, j, maxStep, w, budget)
			}
			if err != nil || limit == 0 {
				return err
			}
			if !done && front < len(g.rows) && g.gap[g.rows[front]] <= g.maxRise(limit) {
				if tail == nil {
					tail = g.farRows(i, g.rows[front], maxMove)
				}
				limit, err = g.tighten(tail, i, j, limit, w, budget)
				if err != nil || limit == 0 {
					return err
				}
			}
			w.CrossChecks++
			count, first := crossSteps(x[j]-h, g.gap[i+j], limit)
			if count == 0 {
				return nil
			}
			out.ImprovingPairs++
			out.ImprovingTriples += uint64(count)
			if first == 1 {
				out.UnitImproving++
			}
			if out.Example == nil || (out.Example.Amount == 1 && first > 1) {
				out.Example = &Transfer{Recipient: i, Donor: j, Amount: first}
			}
			return nil
		}
		exception := func(k int) error {
			j := k - i
			if j == i || g.at(j) == 0 {
				return nil
			}
			w.ExceptionalPairs++
			return check(j)
		}
		if peaks.crossOnly(g, i) {
			if err := exception(peaks.first); err != nil {
				return nil, err
			}
			if err := exception(peaks.last); err != nil {
				return nil, err
			}
			continue
		}
		k, required := g.wall(i, w)
		if err := exception(k); err != nil {
			return nil, err
		}
		order := g.donors
		if k == peaks.first {
			order = peaks.positions
		}
		for _, r := range order {
			if x[r] < required {
				break
			}
			w.MappedPositions++
			if w.MappedPositions+w.RowChecks > budget {
				return nil, errTooWide
			}
			if r == i {
				continue
			}
			if err := check(k - r); err != nil {
				return nil, err
			}
		}
	}
	w.WallExcludedPairs = out.LegalPairs - w.CheckedPairs
	w.WallExcludedTriples = out.LegalTriples - checkedTriples
	return out.finish(x)
}

func (out *Transfers) finish(x []int) (*Transfers, error) {
	if e := out.Example; e != nil {
		y := slices.Clone(x)
		y[e.Donor] -= e.Amount
		y[e.Recipient] += e.Amount
		next, err := transferSquare(y)
		if err != nil {
			return nil, err
		}
		e.NewPeak = slices.Max(next)
		if e.NewPeak >= out.Peak {
			return nil, errors.New("transfer witness did not improve")
		}
		e.NewInputSHA = transferSHA(y)
	}
	out.Complete = true
	return out, nil
}

func transferBytes(x []int) []byte {
	raw := make([]byte, 0, 3*len(x))
	for _, v := range x {
		raw = append(raw, byte(v), byte(v>>8), byte(v>>16))
	}
	return raw
}

func transferSHA(x []int) string {
	hash := sha256.Sum256(transferBytes(x))
	return hex.EncodeToString(hash[:])
}

// Index the first and last peak. To lower a peak the donor must
// participate in a positive product there; adding mass to a cell
// cannot decrease any product left untouched by the withdrawal.
type peakIndex struct {
	first, last int
	positions   []int // first-j, descending by x[first-j]
	maxLast     []int // running maximum of x[last-j] in that order
}

func (g searchGrid) indexPeaks(ties int) peakIndex {
	p := peakIndex{first: g.rows[0], last: g.rows[ties-1]}
	for _, r := range g.donors {
		j := p.first - r
		atLast := g.at(p.last - j)
		if g.at(j) == 0 || atLast == 0 {
			continue
		}
		p.positions = append(p.positions, r)
		if p.first != p.last {
			if n := len(p.maxLast); n > 0 {
				atLast = max(atLast, p.maxLast[n-1])
			}
			p.maxLast = append(p.maxLast, atLast)
		}
	}
	return p
}

// Off both cross rows, a donor has to dominate the recipient strictly
// at BOTH peaks. A prefix maximum can exclude the whole set at once.
// The two exceptional donors still go through the full row checks.
func (p peakIndex) crossOnly(g searchGrid, i int) bool {
	if p.first == p.last {
		return false
	}
	minimum := g.at(p.first - i)
	n := sort.Search(len(p.positions), func(t int) bool {
		return g.x[p.positions[t]] <= minimum
	})
	return n == 0 || p.maxLast[n-1] <= g.at(p.last-i)
}

// Apart from k=i+j a successful move must improve row k at step one
// relative to M. Ignoring the nonnegative donor diagonal gives
// 2(x[k-i]-x[k-j])+[k=2i] < gap[k]. Hence x[k-j] must reach required.
// Start at an actual peak (positive threshold even for a zero extension).
// Searching only some alternative walls weakens pruning, never coverage.
func (g searchGrid) wall(i int, w *TransferWork) (k, required int) {
	w.WallRows++
	return g.wallFrom(g.x, i, w, g.at(g.rows[0]-i)+1)
}

func (g searchGrid) wallFrom(low []int, i int, w *TransferWork, initial int) (k, required int) {
	k, required = g.rows[0], initial
	for _, l := range g.donors[:min(2048, len(g.donors))] {
		if g.x[l]+1 <= required {
			break
		}
		w.WallRows++
		gap := g.gap[i+l]
		if gap > 2*transferHeight+1 {
			continue
		}
		if l != i {
			gap++
		}
		if bound := low[l] + 1 - int(gap/2); bound > required {
			k, required = i+l, bound
		}
	}
	return k, required
}

func (g searchGrid) byGap(a, b int) int {
	return cmp.Or(cmp.Compare(g.gap[a], g.gap[b]), cmp.Compare(a, b))
}

// Outside 2i a non-cross row rises by at most 2s*x[k-i]: even at
// 2j the donor term s*(s-2*x[j]) is negative. At a positive gap G
// only cells with 2*maxMove*x >= G can bind, plus the diagonal.
// Minimize prefix + tall cells + 1 by walking the two sorted lists.
// Scan that many rows directly first: early rejections pay no setup,
// and the remaining tall list cannot grow as the gap increases.
func (g searchGrid) frontSize(peaks int, maxMove uint64) int {
	best, tall := len(g.rows), len(g.donors)
	for a := peaks; a < best; a++ {
		gap := g.gap[g.rows[a]]
		for tall > 0 && 2*maxMove*uint64(g.x[g.donors[tall-1]]) < gap {
			tall--
		}
		best = min(best, a+tall+1)
	}
	return best
}

// Include equality (a tied peak is not a win). Use the common move
// bound, never the first surviving donor's possibly smaller limit.
func (g searchGrid) farRows(i, first int, maxMove uint64) []int {
	tail := []int{}
	if g.byGap(2*i, first) >= 0 {
		tail = append(tail, 2*i)
	}
	for _, l := range g.donors {
		if 2*maxMove*uint64(g.x[l]) < g.gap[first] {
			break
		}
		if l != i && g.byGap(i+l, first) >= 0 {
			tail = append(tail, i+l)
		}
	}
	slices.SortFunc(tail, g.byGap)
	return tail
}

func (g searchGrid) maxRise(limit int) uint64 {
	return uint64(limit) * (2*uint64(g.x[g.donors[0]]) + uint64(limit))
}

// Every change is signed and bounded by 3H^2. Compare it directly to
// the unsigned gap, without adding it to a near-uint64 coefficient.
func below(delta int64, gap uint64) bool { return delta < 0 || uint64(delta) < gap }

// Off the cross row, feasible steps form a prefix (possibly empty):
// linear except for the two convex diagonals. Intersect their upper bounds.
func (g searchGrid) tighten(rows []int, i, j, limit int, w *TransferWork, budget uint64) (int, error) {
	return g.tightenFrom(g.x, rows, i, j, limit, w, budget)
}

func (g searchGrid) tightenFrom(low []int, rows []int, i, j, limit int, w *TransferWork, budget uint64) (int, error) {
	for _, k := range rows {
		gap := g.gap[k]
		if gap > g.maxRise(limit) {
			break
		}
		if k == i+j {
			continue
		}
		w.RowChecks++
		if w.MappedPositions+w.RowChecks > budget {
			return 0, errTooWide
		}
		slope := int64(2 * (at(low, k-i) - g.at(k-j)))
		if k == 2*i || k == 2*j {
			if !below(slope+1, gap) {
				return 0, nil
			}
			if !below(int64(limit)*(slope+int64(limit)), gap) {
				limit = sort.Search(limit, func(s int) bool {
					t := int64(s + 1)
					return !below(t*(slope+t), gap)
				})
			}
		} else if slope >= 0 {
			if uint64(slope) >= gap {
				return 0, nil
			}
			if uint64(slope)*uint64(limit) >= gap {
				limit = int((gap - 1) / uint64(slope))
			}
		}
	}
	return limit, nil
}

// On k=i+j, delta=2*s*(d-s). The forbidden integers form one interval,
// so the acceptable steps can have *two* components or skip step one.
func crossSteps(d int, gap uint64, limit int) (count, first int) {
	left, right := crossIntervals(d, gap, limit)
	count = left + limit - right + 1
	if left > 0 {
		return count, 1
	}
	if right <= limit {
		return count, right
	}
	return 0, 0
}

// Allowed intervals are [1,left] and [right,limit]; either may be empty.
func crossIntervals(d int, gap uint64, limit int) (int, int) {
	ok := func(s int) bool { return below(2*int64(s)*int64(d-s), gap) }
	top := min(limit, max(1, d/2))
	if ok(top) {
		return limit, limit + 1
	}
	left := sort.Search(top, func(t int) bool { return !ok(t + 1) })
	right := top + sort.Search(limit-top+1, func(t int) bool { return ok(top + t) })
	return left, right
}
