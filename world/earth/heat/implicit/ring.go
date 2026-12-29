package implicit

import "cmp"

// Use the smallest cyclic sequence of physical face data as a stable
// factorization origin. Relabeling longitude then cannot shift the floating
// pivot order, or decide which faces cross a whole-unit rounding boundary.
func (s *Solver) ringOriginAndPeriod(work *lineWork, start, stride int, faces []int) (int, int) {
	n := len(faces)
	compare := func(i, j int) int {
		i, j = i%n, j%n
		if diff := cmp.Compare(work.specificEnergy[i], work.specificEnergy[j]); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(work.specificVapor[i], work.specificVapor[j]); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(s.columns[start+i*stride].invMass, s.columns[start+j*stride].invMass); diff != 0 {
			return diff
		}
		return cmp.Compare(s.faces[faces[i]].FactorKgPerM2, s.faces[faces[j]].FactorKgPerM2)
	}
	// Skip whole losing prefixes to find the least rotation in linear time.
	i, j, length := 0, 1, 0
	for i < n && j < n && length < n {
		switch compare(i+length, j+length) {
		case 0:
			length++
			continue
		case -1:
			j += length + 1
			if j <= i {
				j = i + 1
			}
		case 1:
			i += length + 1
			if i <= j {
				i = j + 1
			}
		}
		length = 0
	}
	origin := min(i, j)
	period := n
	if length == n {
		// Multiple identical minimum rotations: find the repeating period
		// from the longest proper prefix also equal to a suffix.
		prefix := work.prefix[:n]
		prefix[0] = 0
		for i := 1; i < n; i++ {
			p := prefix[i-1]
			for p > 0 && compare(i, p) != 0 {
				p = prefix[p-1]
			}
			if compare(i, p) == 0 {
				p++
			}
			prefix[i] = p
		}
		if candidate := n - prefix[n-1]; n%candidate == 0 {
			period = candidate
		}
	}
	return origin, period
}

func equalPeriodicFluxes(flux []float64, period int) {
	if period == len(flux) {
		return
	}
	for offset := range period {
		var sum float64
		for i := offset; i < len(flux); i += period {
			sum += flux[i]
		}
		mean := sum / float64(len(flux)/period)
		for i := offset; i < len(flux); i += period {
			flux[i] = mean
		}
	}
}
