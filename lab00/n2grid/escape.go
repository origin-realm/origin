package n2grid

import (
	"cmp"
	"errors"
	"slices"
)

const escapeSchema = "0x00.autoconv.escape.u24le.v1"

var (
	errEscapeLimit = errors.New("escape support or exact cover exceeds work limit; no certified lower bound")
	errEscapeZero  = errors.New("escape requires a positive original peak")
)

type escapeLimits struct {
	support, cover, placement int
}

// EscapePeakRow lists exactly the cells participating in positive products
// at one original peak coefficient. Indices are zero-based and noncyclic.
type EscapePeakRow struct {
	Index   int   `json:"index"`
	Support []int `json:"support"`
}

// EscapeReport certifies a necessary lower bound, not a complete search
// of the transfer graph. A witness matching the lower bound also certifies
// the shortest length, but says nothing about the optimal terminal peak.
type EscapeReport struct {
	Schema              string          `json:"schema"`
	Complete            bool            `json:"complete"`
	InputSHA            string          `json:"input_sha256"`
	N                   int             `json:"n"`
	Peak                uint64          `json:"peak,string"`
	PeakRows            []EscapePeakRow `json:"peak_rows"`
	DonorLowerBound     int             `json:"donor_lower_bound"`
	DonorCover          []int           `json:"donor_cover"`
	CoverCertificate    EscapeCover     `json:"cover_certificate"`
	ShortestEscapeSteps *int            `json:"shortest_escape_steps,omitempty"`
	Witness             *EscapeWitness  `json:"witness"`
	Work                EscapeWork      `json:"work"`
}

// EscapeCover identifies the exact cover decision proved using PeakRows.
// Every set of at most RefutedThrough positions misses some peak row.
type EscapeCover struct {
	Method         string `json:"method"`
	RefutedThrough int    `json:"refuted_through"`
}

// EscapeWitness binds each step and the complete verified terminal vector.
type EscapeWitness struct {
	Steps               []Transfer `json:"steps"`
	FinalPeak           uint64     `json:"final_peak,string"`
	FinalInputSHA       string     `json:"final_input_sha256"`
	FinalFirstPeakIndex int        `json:"final_first_peak_index"`
	FinalPeakTies       int        `json:"final_peak_ties"`
}

type EscapeWork struct {
	SupportChecks     int   `json:"support_checks"`
	CoverChecks       int   `json:"cover_checks"`
	PlacementChecks   int   `json:"placement_checks"`
	PlacementLimitHit bool  `json:"placement_limit_hit"`
	OneStepChecks     int64 `json:"one_step_checks,omitempty"`
	OneStepLimitHit   bool  `json:"one_step_limit_hit,omitempty"`
}

// ReadEscapeWithGrid reads one pinned grid. The returned bytes are nil
// if the bounded witness construction found no matching path.
func ReadEscapeWithGrid(root, relative, pin string) (*EscapeReport, []byte, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	return SolveEscapeWithGridBytes(raw, pin)
}

// SolveEscapeWithGridBytes computes an exact hitting set of original peak
// supports. If every cell participating in an original peak coefficient
// stayed at least as high, that row could not decrease: every originally
// positive product would stay as high and the rest cannot be negative.
// Therefore the net-decreasing cells must meet every support, and each
// distinct net-decreasing cell requires at least one transfer as donor.
// The exact cover search allows at most 32 donors. If support extraction
// or the exact search refuses the input, no report or grid is returned.
func SolveEscapeWithGridBytes(raw []byte, pin string) (*EscapeReport, []byte, error) {
	return solveEscape(raw, pin, escapeLimits{
		support: 2_000_000, cover: 4_000_000, placement: 2_000_000,
	})
}

func solveEscape(raw []byte, pin string, limits escapeLimits) (*EscapeReport, []byte, error) {
	x, digest, err := decodeTransfers(raw, pin)
	if err != nil {
		return nil, nil, err
	}
	if slices.Max(x) == 0 {
		return nil, nil, errEscapeZero
	}
	rows, err := transferSquare(x)
	if err != nil {
		return nil, nil, err
	}
	report := &EscapeReport{Schema: escapeSchema, InputSHA: digest, N: len(x), Peak: slices.Max(rows)}
	for k, coefficient := range rows {
		if coefficient == report.Peak {
			report.PeakRows = append(report.PeakRows, EscapePeakRow{Index: k})
		}
	}
	present := occupiedEscapeCells(x)
	if len(present) > limits.support/len(report.PeakRows) {
		return nil, nil, errEscapeLimit
	}
	edges := make([][]int, len(report.PeakRows))
	for i := range report.PeakRows {
		for _, j := range present {
			if at(x, report.PeakRows[i].Index-j) != 0 {
				edges[i] = append(edges[i], j)
			}
		}
		report.PeakRows[i].Support = edges[i]
	}
	report.Work.SupportChecks = len(present) * len(edges)
	// Stable ordering makes the smallest uncovered support the next branch.
	slices.SortStableFunc(edges, func(a, b []int) int { return cmp.Compare(len(a), len(b)) })
	search := escapeCoverSearch{left: limits.cover}
	for depth := 1; depth <= 32; depth++ {
		report.DonorCover = search.visit(edges, nil, depth)
		if search.exhausted {
			return nil, nil, errEscapeLimit
		}
		if report.DonorCover != nil {
			break
		}
	}
	if report.DonorCover == nil {
		return nil, nil, errEscapeLimit
	}
	slices.Sort(report.DonorCover)
	report.DonorLowerBound = len(report.DonorCover)
	report.CoverCertificate = EscapeCover{Method: "branch-on-uncovered-support.v1", RefutedThrough: report.DonorLowerBound - 1}
	report.Complete = true
	report.Work.CoverChecks = limits.cover - search.left

	placement := escapePlacement{left: limits.placement, peak: report.Peak}
	moves := placement.construct(x, rows, report.DonorCover)
	report.Work.PlacementChecks = limits.placement - placement.left
	report.Work.PlacementLimitHit = placement.exhausted
	// A minimum cover certifies the lower bound, not the only possible donor.
	if moves == nil && !placement.exhausted && placement.left > 0 && report.DonorLowerBound == 1 && streamable(x) {
		var best descentStep
		var scan TwoStepWork
		err := streamSteps(x, report.Peak, false, &scan, func(a descentStep) {
			if best.peak == 0 || a.peak < best.peak || a.peak == best.peak && stepOrder(a, best) < 0 {
				best = a
			}
		})
		report.Work.OneStepChecks = scan.Evaluated
		switch err {
		case nil:
			if best.peak != 0 {
				moves = []move{best.m}
			}
		case errLookahead:
			report.Work.OneStepLimitHit = true
		default:
			return nil, nil, err
		}
	}
	if moves == nil {
		return report, nil, nil
	}
	witness, grid, err := replayEscape(x, rows, moves, report.Peak)
	if err != nil {
		return nil, nil, err
	}
	report.Witness = witness
	steps := len(witness.Steps)
	if steps != report.DonorLowerBound {
		return nil, nil, errors.New("escape witness length does not match the donor lower bound")
	}
	report.ShortestEscapeSteps = &steps
	return report, grid, nil
}

type escapeCoverSearch struct {
	left      int
	exhausted bool
}

// Branch exhaustively on the members of the first uncovered row. Each
// recursive edge list contains exactly the rows missed by the current set.
func (s *escapeCoverSearch) visit(edges [][]int, chosen []int, slots int) []int {
	if len(edges) == 0 {
		return chosen
	}
	if slots == 0 {
		return nil
	}
	next := make([][]int, 0, len(edges)-1)
	for _, donor := range edges[0] {
		next = next[:0]
		for _, edge := range edges[1:] {
			if s.left == 0 {
				s.exhausted = true
				return nil
			}
			s.left--
			if _, hit := slices.BinarySearch(edge, donor); !hit {
				next = append(next, edge)
			}
		}
		if solution := s.visit(next, append(chosen, donor), slots-1); solution != nil || s.exhausted {
			return solution
		}
	}
	return nil
}
