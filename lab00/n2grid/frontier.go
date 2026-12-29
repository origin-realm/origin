package n2grid

import (
	"cmp"
	"errors"
	"slices"
)

const (
	frontierMaxCells = 128
	frontierMaxMass  = 32
)

var (
	errFrontierSize = errors.New("frontier requires at most 128 cells and total mass at most 32")
	errFrontierWork = errors.New("frontier exceeds work limit; no complete ranking")
)

// FrontierReport ranks every improving path of length one or two. No
// restriction is imposed on the first peak of a two-move path.
type FrontierReport struct {
	Schema           string        `json:"schema"`
	Complete         bool          `json:"complete"`
	InputSHA         string        `json:"input_sha256"`
	N                int           `json:"n"`
	Mass             int           `json:"mass"`
	Peak             uint64        `json:"peak,string"`
	PeakTies         int           `json:"peak_ties"`
	Energy           uint64        `json:"energy,string"`
	OneStepPaths     int           `json:"one_step_paths"`
	TwoStepPaths     int           `json:"two_step_paths"`
	ImprovingOneStep int           `json:"improving_one_step"`
	ImprovingTwoStep int           `json:"improving_two_step"`
	MinimumPeakPaths int           `json:"minimum_peak_paths"`
	Pick             string        `json:"pick"`
	Best             *FrontierPath `json:"best"`
	PeakLex          *FrontierPath `json:"peak_lex"`
	Shortest         *FrontierPath `json:"shortest"`
	Work             FrontierWork  `json:"work"`
}

type FrontierPath struct {
	Steps               []Transfer `json:"steps"`
	FinalPeak           uint64     `json:"final_peak,string"`
	FinalPeakTies       int        `json:"final_peak_ties"`
	FinalEnergy         uint64     `json:"final_energy,string"`
	IntermediatePeak    uint64     `json:"intermediate_peak,string,omitempty"`
	FinalFirstPeakIndex int        `json:"final_first_peak_index"`
	FinalInputSHA       string     `json:"final_input_sha256"`
}

type FrontierWork struct {
	// RowChecks is the charged search work: copies, row updates and scores,
	// including one probe per second-withdrawal block. If that block needs a
	// full score, the probe supplies one of its rows rather than adding work.
	RowChecks int `json:"row_checks"`
	// RemovalExcluded counts every second path rejected by its withdrawal
	// block, whether the probe or the full score proves the rejection.
	RemovalExcluded int `json:"removal_excluded_second_paths"`
}

// Selected is the route whose grid was returned by the solver.
func (r *FrontierReport) Selected() *FrontierPath {
	switch r.Pick {
	case "peak-lex":
		return r.PeakLex
	case "shortest":
		return r.Shortest
	default:
		return r.Best
	}
}

// ReadFrontierWithGrid uses the existing pinned u24le grid contract.
func ReadFrontierWithGrid(root, relative, pin, pick string) (*FrontierReport, []byte, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	return SolveFrontierWithGridBytes(raw, pin, pick)
}

// SolveFrontierWithGridBytes returns only the selected terminal bytes and
// independently verifies every reported recommendation.
func SolveFrontierWithGridBytes(raw []byte, pin, pick string) (*FrontierReport, []byte, error) {
	return solveFrontier(raw, pin, pick, transferBudget)
}

type frontierScore struct {
	peak, energy uint64
	ties         int
}

type frontierPath struct {
	moves        [2]move
	size         int
	intermediate uint64
	final        frontierScore
}

func frontierLex(a, b frontierPath) int {
	for i := 0; i < min(a.size, b.size); i++ {
		u, v := a.moves[i], b.moves[i]
		if c := cmp.Or(cmp.Compare(u.j, v.j), cmp.Compare(u.i, v.i), cmp.Compare(u.s, v.s)); c != 0 {
			return c
		}
	}
	return cmp.Compare(a.size, b.size)
}

func frontierRank(a, b frontierPath) int {
	return cmp.Or(cmp.Compare(a.final.peak, b.final.peak), cmp.Compare(a.final.ties, b.final.ties),
		cmp.Compare(a.final.energy, b.final.energy), cmp.Compare(a.intermediate, b.intermediate),
		cmp.Compare(a.size, b.size), frontierLex(a, b))
}

type frontierSearch struct {
	report   *FrontierReport
	budget   int
	peakRow  int
	best     frontierPath
	peakLex  frontierPath
	shortest frontierPath
}

func (s *frontierSearch) debit(n int) bool {
	if n > s.budget-s.report.Work.RowChecks {
		return false
	}
	s.report.Work.RowChecks += n
	return true
}

func (s *frontierSearch) accept(p frontierPath) {
	if p.size == 1 {
		s.report.ImprovingOneStep++
	} else {
		s.report.ImprovingTwoStep++
	}
	if s.best.size == 0 || p.final.peak < s.best.final.peak {
		s.report.MinimumPeakPaths = 0
	}
	if s.best.size == 0 || p.final.peak <= s.best.final.peak {
		s.report.MinimumPeakPaths++
	}
	if s.best.size == 0 || frontierRank(p, s.best) < 0 {
		s.best = p
	}
	if s.peakLex.size == 0 || cmp.Or(cmp.Compare(p.final.peak, s.peakLex.final.peak), frontierLex(p, s.peakLex)) < 0 {
		s.peakLex = p
	}
	if s.shortest.size == 0 || cmp.Or(cmp.Compare(p.size, s.shortest.size), frontierRank(p, s.shortest)) < 0 {
		s.shortest = p
	}
}

func solveFrontier(raw []byte, pin, pick string, budget int) (*FrontierReport, []byte, error) {
	if pick == "" {
		pick = "best"
	}
	if pick != "best" && pick != "peak-lex" && pick != "shortest" {
		return nil, nil, errors.New("invalid frontier pick")
	}
	x, digest, err := decodeTransfers(raw, pin)
	if err != nil {
		return nil, nil, err
	}
	if len(x) > frontierMaxCells {
		return nil, nil, errFrontierSize
	}
	mass := 0
	for _, h := range x {
		mass += h
		if mass > frontierMaxMass {
			return nil, nil, errFrontierSize
		}
	}
	// Even putting all mass in one cell leaves ample recipient capacity.
	// Thus every grid of this mass has exactly (n-1)*mass legal moves.
	directions := (len(x) - 1) * mass
	report := &FrontierReport{
		Schema: "0x00.autoconv.frontier.u24le.v1", InputSHA: digest, N: len(x), Mass: mass,
		Pick: pick, OneStepPaths: directions, TwoStepPaths: directions * directions,
	}
	if mass == 0 {
		report.PeakTies = 2*len(x) - 1
		report.Complete = true
		return report, nil, nil
	}
	rows, err := transferSquare(x)
	if err != nil {
		return nil, nil, err
	}
	original := scoreFrontierRows(rows)
	report.Peak, report.PeakTies, report.Energy = original.peak, original.ties, original.energy
	s := frontierSearch{report: report, budget: budget, peakRow: slices.Index(rows, original.peak)}
	if err := s.enumerate(x, rows); err != nil {
		return nil, nil, err
	}
	report.Best, err = verifyFrontier(x, s.best)
	if err != nil {
		return nil, nil, err
	}
	report.PeakLex, err = verifyFrontier(x, s.peakLex)
	if err != nil {
		return nil, nil, err
	}
	report.Shortest, err = verifyFrontier(x, s.shortest)
	if err != nil {
		return nil, nil, err
	}
	report.Complete = true
	selected := report.Selected()
	if selected == nil {
		return report, nil, nil
	}
	y := slices.Clone(x)
	for _, step := range selected.Steps {
		y[step.Donor] -= step.Amount
		y[step.Recipient] += step.Amount
	}
	return report, transferBytes(y), nil
}

func verifyFrontier(x []int, p frontierPath) (*FrontierPath, error) {
	if p.size == 0 {
		return nil, nil
	}
	y := slices.Clone(x)
	var tail result
	out := &FrontierPath{IntermediatePeak: p.intermediate, FinalPeak: p.final.peak}
	for k, m := range p.moves[:p.size] {
		expected := p.final.peak
		if k+1 < p.size {
			expected = p.intermediate
		}
		step, r, err := verifyMove(y, m, expected)
		if err != nil {
			return nil, err
		}
		out.Steps = append(out.Steps, *step)
		tail = r
	}
	rows, err := transferSquare(y)
	if err != nil {
		return nil, err
	}
	verified := scoreFrontierRows(rows)
	if verified != p.final {
		return nil, errors.New("inconsistent frontier terminal ranking")
	}
	out.FinalPeakTies, out.FinalEnergy = tail.count, verified.energy
	out.FinalFirstPeakIndex = tail.first
	out.FinalInputSHA = out.Steps[len(out.Steps)-1].NewInputSHA
	return out, nil
}
