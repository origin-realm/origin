package n2grid

// FlatSteps counts ordered paths that preserve the initial peak exactly
// once and then strictly lower it. It is not a strict two-step report.
type FlatSteps struct {
	Schema               string      `json:"schema"`
	Complete             bool        `json:"complete"`
	InputSHA             string      `json:"input_sha256"`
	N                    int         `json:"n"`
	Peak                 uint64      `json:"peak,string"`
	FirstMoves           int         `json:"first_moves"`
	ContinuingFirstMoves int         `json:"continuing_first_moves"`
	Paths                int         `json:"flat_then_lower_paths"`
	Best                 *Descent    `json:"best"`
	BestCount            int         `json:"best_count"`
	Work                 TwoStepWork `json:"work"`
}

// SolveFlatStepsBytes checks one stable u24le snapshot. The default
// indexed scorer and prefix reference use identical candidate sets.
func SolveFlatStepsBytes(raw []byte, pin, method string) (*FlatSteps, error) {
	return flatSteps(raw, pin, method, nil)
}

// SolveFlatStepsWithGridBytes also returns the verified final grid,
// or nil when the completed search has no qualifying two-step path.
func SolveFlatStepsWithGridBytes(raw []byte, pin, method string) (*FlatSteps, []byte, error) {
	var grid []byte
	report, err := flatSteps(raw, pin, method, func(x []int) { grid = transferBytes(x) })
	if err != nil {
		return nil, nil, err
	}
	return report, grid, nil
}

// ReadFlatStepsWithGrid reads a single file under a static evidence root.
func ReadFlatStepsWithGrid(root, relative, pin, method string) (*FlatSteps, []byte, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	return SolveFlatStepsWithGridBytes(raw, pin, method)
}

func flatSteps(raw []byte, pin, method string, keep func([]int)) (*FlatSteps, error) {
	r, err := solveTwoSteps(raw, pin, method, firstPeakRule{flat: true}, keep)
	if err != nil {
		return nil, err
	}
	return &FlatSteps{
		Schema:   "0x00.autoconv.flat-then-lower.u24le.v1",
		Complete: r.Complete, InputSHA: r.InputSHA, N: r.N, Peak: r.Peak,
		FirstMoves: r.FirstMoves, ContinuingFirstMoves: r.ContinuingFirstMoves,
		Paths: r.Paths, Best: r.Best, BestCount: r.BestCount, Work: r.Work,
	}, nil
}
