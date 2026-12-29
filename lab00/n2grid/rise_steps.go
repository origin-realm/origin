package n2grid

import "errors"

// RiseSteps counts ordered paths in a positive first-peak rise band that
// reach a terminal peak strictly below the original one.
type RiseSteps struct {
	Schema               string      `json:"schema"`
	Complete             bool        `json:"complete"`
	InputSHA             string      `json:"input_sha256"`
	N                    int         `json:"n"`
	Peak                 uint64      `json:"peak,string"`
	MinRise              uint64      `json:"min_rise,string,omitempty"` // zero denotes the default 1
	MaxRise              uint64      `json:"max_rise,string"`
	FirstMoves           int         `json:"first_moves"`
	ContinuingFirstMoves int         `json:"continuing_first_moves"`
	Paths                int         `json:"rise_then_below_paths"`
	Best                 *Descent    `json:"best"`
	BestCount            int         `json:"best_count"`
	Work                 TwoStepWork `json:"work"`
}

// ReadRiseStepsWithGrid reads the pinned input and returns the verified
// terminal grid, or nil when the completed search found no path.
func ReadRiseStepsWithGrid(root, relative, pin, method string, maxRise uint64) (*RiseSteps, []byte, error) {
	return ReadRiseBandWithGrid(root, relative, pin, method, 1, maxRise)
}

// ReadRiseBandWithGrid reads the pinned input and searches the inclusive rise band.
func ReadRiseBandWithGrid(root, relative, pin, method string, minRise, maxRise uint64) (*RiseSteps, []byte, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	return SolveRiseBandWithGridBytes(raw, pin, method, minRise, maxRise)
}

// SolveRiseStepsWithGridBytes operates on one stable u24le snapshot.
func SolveRiseStepsWithGridBytes(raw []byte, pin, method string, maxRise uint64) (*RiseSteps, []byte, error) {
	return SolveRiseBandWithGridBytes(raw, pin, method, 1, maxRise)
}

// SolveRiseBandWithGridBytes checks the inclusive band on one stable u24le snapshot.
func SolveRiseBandWithGridBytes(raw []byte, pin, method string, minRise, maxRise uint64) (*RiseSteps, []byte, error) {
	if minRise == 0 || maxRise < minRise {
		return nil, nil, errors.New("rise band must satisfy 1 <= minimum <= maximum")
	}
	var grid []byte
	r, err := solveTwoSteps(raw, pin, method, firstPeakRule{minRise: minRise, maxRise: maxRise}, func(x []int) { grid = transferBytes(x) })
	if err != nil {
		return nil, nil, err
	}
	if minRise == 1 {
		minRise = 0 // Preserve the existing report for the default lower endpoint.
	}
	return &RiseSteps{
		Schema:   "0x00.autoconv.rise-then-below.u24le.v1",
		Complete: r.Complete, InputSHA: r.InputSHA, N: r.N, Peak: r.Peak, MinRise: minRise, MaxRise: maxRise,
		FirstMoves: r.FirstMoves, ContinuingFirstMoves: r.ContinuingFirstMoves,
		Paths: r.Paths, Best: r.Best, BestCount: r.BestCount, Work: r.Work,
	}, grid, nil
}
