package implicit

import "fmt"

// Solve the backward-Euler equations directly for the oriented, integrated
// face flux F rather than recovering it by subtracting almost equal final
// temperatures on a stiff polar ring. For the face i→j:
//
//	F/A + (F − previous)/M_i + (F − next)/M_j = x_i − x_j
//
// A is dt times the symmetric (mass/second) conductance and x is specific
// dry static energy or vapor mass ratio. The same matrix advances both.
// A nonperiodic line has absent faces at both ends; a periodic line adds
// the symmetric corner by a rank-one correction to the tridiagonal solve.
func solveLine(diagonal, off, dry, wet, correction []float64, corner float64) error {
	n := len(diagonal)
	var gamma float64
	if corner != 0 {
		gamma = -diagonal[0]
		diagonal[0] -= gamma
		diagonal[n-1] -= corner * corner / gamma
		clear(correction[:n])
		correction[0], correction[n-1] = gamma, corner
	}
	for i := 1; i < n; i++ {
		if !positiveFinite(diagonal[i-1]) {
			return fmt.Errorf("nonpositive or nonfinite pivot at face %d", i-1)
		}
		coefficient := off[i-1] / diagonal[i-1]
		diagonal[i] -= coefficient * off[i-1]
		dry[i] -= coefficient * dry[i-1]
		wet[i] -= coefficient * wet[i-1]
		if corner != 0 {
			correction[i] -= coefficient * correction[i-1]
		}
	}
	if !positiveFinite(diagonal[n-1]) {
		return fmt.Errorf("nonpositive or nonfinite last face pivot")
	}
	dry[n-1] /= diagonal[n-1]
	wet[n-1] /= diagonal[n-1]
	if corner != 0 {
		correction[n-1] /= diagonal[n-1]
	}
	for i := n - 2; i >= 0; i-- {
		dry[i] = (dry[i] - off[i]*dry[i+1]) / diagonal[i]
		wet[i] = (wet[i] - off[i]*wet[i+1]) / diagonal[i]
		if corner != 0 {
			correction[i] = (correction[i] - off[i]*correction[i+1]) / diagonal[i]
		}
	}
	if corner != 0 {
		end := corner / gamma
		denominator := 1 + correction[0] + end*correction[n-1]
		if !positiveFinite(denominator) {
			return fmt.Errorf("nonpositive or nonfinite cyclic face pivot")
		}
		dryScale := (dry[0] + end*dry[n-1]) / denominator
		wetScale := (wet[0] + end*wet[n-1]) / denominator
		for i := range n {
			dry[i] -= dryScale * correction[i]
			wet[i] -= wetScale * correction[i]
		}
	}
	return nil
}
