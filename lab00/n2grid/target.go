package n2grid

import "errors"

const (
	targetMaxCells     = 16
	targetMaxMass      = 32
	targetMaxTransfers = 3
	targetMaxWork      = 2_000_000
	targetMaxStates    = 150_000
)

// TargetReport distinguishes an exact shortest witness, a complete bounded
// exclusion, and a partial search. Only completed depths refute a route.
type TargetReport struct {
	Schema         string     `json:"schema"`
	InputSHA       string     `json:"input_sha256"`
	Peak           uint64     `json:"peak,string"`
	TargetPeak     uint64     `json:"target_peak,string"`
	MaxTransfers   int        `json:"max_transfers"`
	WorkLimit      uint64     `json:"work_limit"`
	WorkUsed       uint64     `json:"work_used"`
	ScoredGrids    int        `json:"scored_grids"`
	RefutedThrough int        `json:"refuted_through"`
	Stop           string     `json:"stop"`
	Steps          []Transfer `json:"steps,omitempty"`
}

type targetGrid [targetMaxCells]uint8

type targetState struct {
	grid   targetGrid
	parent int
	move   move
	peak   uint64
}

// ReadTargetWithGrid finds an exact shortest route to a fixed lower peak on
// a small grid. A legal move can transfer any positive integral amount. No
// guard on intermediate peaks is used. The private successor bytes are only
// returned after replay. Work counts every legal move examined, with repeats.
func ReadTargetWithGrid(root, relative, pin string, targetPeak uint64, maxTransfers int, workLimit uint64) (*TargetReport, []byte, error) {
	if maxTransfers < 1 || maxTransfers > targetMaxTransfers || workLimit < 1 || workLimit > targetMaxWork {
		return nil, nil, errors.New("target search requires 1 to 3 transfers and a work limit from 1 to 2000000")
	}
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	x, digest, err := decodeTransfers(raw, pin)
	if err != nil {
		return nil, nil, err
	}
	if len(x) > targetMaxCells {
		return nil, nil, errors.New("target search requires at most 16 cells")
	}
	var grid targetGrid
	mass := 0
	for i, height := range x {
		mass += height
		if mass > targetMaxMass {
			return nil, nil, errors.New("target search requires total mass at most 32")
		}
		grid[i] = uint8(height)
	}
	startPeak := targetGridPeak(grid[:len(x)])
	if targetPeak >= startPeak {
		return nil, nil, errors.New("target search requires a strictly lower target peak")
	}
	report := &TargetReport{Schema: "0x00.autoconv.target-shortest.u24le.v1", InputSHA: digest,
		Peak: startPeak, TargetPeak: targetPeak, MaxTransfers: maxTransfers, WorkLimit: workLimit}
	return searchTarget(x, grid, report)
}

func searchTarget(x []int, start targetGrid, report *TargetReport) (*TargetReport, []byte, error) {
	states := []targetState{{grid: start}}
	seen := map[targetGrid]struct{}{start: {}}
	peakRow := 0
	if report.MaxTransfers == 2 {
		// Any fixed row is a valid lower bound. Prefer the first initial
		// maximum: many failed last moves leave it above the target.
		for i := 0; i < 2*len(x)-1; i++ {
			if targetRow(start[:len(x)], i) == report.Peak {
				peakRow = i
				break
			}
		}
	}
	left := 0
	for depth := 1; depth <= report.MaxTransfers; depth++ {
		guard := depth == 2 && report.MaxTransfers == 2
		right := len(states)
		if left == right {
			break
		}
		for ; left < right; left++ {
			grid := states[left].grid
			heights := grid[:len(x)]
			var row uint64
			if guard {
				row = targetRow(heights, peakRow)
			}
			for donor, supply := range heights {
				var rejected uint8
				if guard {
					rejected = targetRejectedWithdrawals(heights, row, report.TargetPeak, peakRow, donor)
				}
				for recipient := range x {
					if recipient == donor {
						continue
					}
					for amount := uint8(1); amount <= supply; amount++ {
						if report.WorkUsed == report.WorkLimit {
							report.Stop = "work-limit"
							return report, nil, nil
						}
						report.WorkUsed++
						if amount <= rejected {
							// This edge is still charged. Leave its impossible
							// terminal grid out of the scored-state table.
							continue
						}
						next := grid
						next[donor] -= amount
						next[recipient] += amount
						if _, ok := seen[next]; ok {
							continue
						}
						if len(states) == targetMaxStates {
							report.Stop = "state-limit"
							return report, nil, nil
						}
						peak := targetGridPeak(next[:len(x)])
						report.ScoredGrids++
						states = append(states, targetState{next, left, move{donor, recipient, int(amount)}, peak})
						seen[next] = struct{}{}
						if peak <= report.TargetPeak {
							return replayTarget(x, states, report, depth)
						}
					}
				}
			}
		}
		report.RefutedThrough = depth
	}
	report.RefutedThrough = report.MaxTransfers
	report.Stop = "covered"
	return report, nil, nil
}

func targetRow(x []uint8, row int) uint64 {
	var value uint64
	for left := max(0, row-len(x)+1); left <= min(row, len(x)-1); left++ {
		value += uint64(x[left]) * uint64(x[row-left])
	}
	return value
}

// A deposit cannot reduce any row. Reject the prefix of withdrawal amounts
// whose original peak row is already over the target. Only the final depth
// of the two-move search uses this; intermediate states must remain open.
func targetRejectedWithdrawals(x []uint8, row, peak uint64, peakRow, donor int) uint8 {
	if row <= peak {
		return 0
	}
	other := peakRow - donor
	if other < 0 || other >= len(x) || x[other] == 0 {
		return x[donor]
	}
	for amount := uint8(1); amount <= x[donor]; amount++ {
		q := uint64(amount)
		removed := 2 * q * uint64(x[other])
		if other == donor {
			removed -= q * q
		}
		if row-removed <= peak {
			return amount - 1
		}
	}
	return x[donor]
}

// Every row is bounded by mass² <= 1024, so the small-grid scorer can skip
// allocating an NTT per state. Verify recommendations with the existing NTT.
func targetGridPeak(x []uint8) uint64 {
	var rows [2*targetMaxCells - 1]uint16
	var peak uint16
	for i, a := range x {
		if a == 0 {
			continue
		}
		for j, b := range x {
			rows[i+j] += uint16(a) * uint16(b)
			peak = max(peak, rows[i+j])
		}
	}
	return uint64(peak)
}

func replayTarget(x []int, states []targetState, report *TargetReport, depth int) (*TargetReport, []byte, error) {
	var route [targetMaxTransfers]targetState
	index := len(states) - 1
	for i := depth - 1; i >= 0; i-- {
		route[i] = states[index]
		index = states[index].parent
	}
	for _, step := range route[:depth] {
		verified, _, err := verifyMove(x, step.move, step.peak)
		if err != nil {
			return nil, nil, err
		}
		report.Steps = append(report.Steps, *verified)
	}
	report.Stop = "witness"
	return report, transferBytes(x), nil
}
