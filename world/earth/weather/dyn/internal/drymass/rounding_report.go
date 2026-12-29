package drymass

// StepWithRoundingReport settles with the original Step and identifies
// nonzero input on active faces rounded to zero kg. It inspects the actual
// plan, not an independently rounded approximation. The arrays must have the
// same layout as Step; SettleTransport validates unused boundary slots.
func (l *Ledger) StepWithRoundingReport(dt float64, x, y, w []float64) ([3][]int, error) {
	return l.StepWithRoundingReportAndCarryLimit(dt, x, y, w, 0)
}

// StepWithRoundingReportAndCarryLimit applies a denominator bit budget to
// the exact wet carry before a step commits. A zero budget preserves the
// unrestricted internal Step behavior. Failed steps emit no rounding report.
func (l *Ledger) StepWithRoundingReportAndCarryLimit(dt float64, x, y, w []float64, maxCarryBits int) ([3][]int, error) {
	return l.StepWithSubdividedRoundingReport(dt, x, y, w, 1, maxCarryBits)
}

// StepWithSubdividedRoundingReport divides each 150-second payment interval
// into subdivisions equal payment intervals, with the same whole-step
// rounding and optional carry budget.
func (l *Ledger) StepWithSubdividedRoundingReport(dt float64, x, y, w []float64, subdivisions, maxCarryBits int) ([3][]int, error) {
	var rounded [3][]int
	if err := l.step(dt, x, y, w, subdivisions, maxCarryBits); err != nil {
		return rounded, err
	}
	cells := len(l.stocks)
	for i, f := range l.faces {
		if f.base != 0 || f.paymentBits != 0 {
			continue
		}
		switch {
		case i < cells:
			if x[i] != 0 {
				rounded[0] = append(rounded[0], i)
			}
		case i < l.wStart:
			if y[f.to] != 0 {
				rounded[1] = append(rounded[1], f.to)
			}
		default:
			if w[f.from] != 0 {
				rounded[2] = append(rounded[2], f.from)
			}
		}
	}
	return rounded, nil
}
