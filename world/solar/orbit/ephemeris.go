package orbit

// Two outer legs and the central leg sum to one interval. Their seventh
// powers sum to zero: a = 1/(2-2^(1/7)), b = 1-2*a. The composition raises
// the symmetric Newtonian method from sixth to eighth order.
const ephemerisOuter = 1.1161829393253857
const ephemerisMiddle = 1 - 2*ephemerisOuter

// IntegrateEphemerisStep advances by one signed day-table step, leaving the
// ledger step unchanged. It uses 21 drifts and 24 kicks. The kick's 1PN and
// spin updates retain their existing approximations; eighth order describes
// only the Newtonian composition, not the full model. Legacy ledger replay
// and the older daily API do not use this step.
func IntegrateEphemerisStep(s State, days float64) (State, error) {
	if !s.valid() || !(-1 <= days && days <= 1) {
		return State{}, errInvalidState
	}
	for _, fraction := range [...]float64{ephemerisOuter, ephemerisMiddle, ephemerisOuter} {
		integrate(&s, days*fraction, 1)
	}
	s.Spin = s.Spin.unit()
	if !s.valid() {
		return State{}, errInvalidState
	}
	return s, nil
}
