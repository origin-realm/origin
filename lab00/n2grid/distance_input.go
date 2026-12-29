package n2grid

// ReadDistanceWithGrid reads a pinned u24le input from the trusted evidence
// directory before invoking the bounded distance solver.
func ReadDistanceWithGrid(root, relative, pin string, opts DistanceOptions) (*DistanceReport, []byte, error) {
	raw, err := readTransferFile(root, relative)
	if err != nil {
		return nil, nil, err
	}
	return SolveDistanceWithGridBytes(raw, pin, opts)
}
