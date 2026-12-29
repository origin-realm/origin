package whole

// Energy is Jm2*area + RemJ joules, with 0 <= RemJ < area even when negative.
type Energy struct {
	Jm2  int64 `json:"j_m2"`
	RemJ int64 `json:"remainder_j"`
}

// EnergyFromWideJ normalizes whole joules using floor division. For example,
// minus one joule over four m² is Jm2=-1, RemJ=3, not Jm2=0, RemJ=-1.
func EnergyFromWideJ(value WideJ, area int64) (Energy, error) {
	q, r, err := DivWide(value, area)
	if err != nil {
		return Energy{}, err
	}
	if r < 0 {
		if q == -1<<63 {
			return Energy{}, ErrRange
		}
		q--
		r += area
	}
	return Energy{Jm2: q, RemJ: r}, nil
}

// WideJFromEnergy validates and reconstructs exact whole joules.
func WideJFromEnergy(value Energy, area int64) (WideJ, error) {
	if area <= 0 || value.RemJ < 0 || value.RemJ >= area {
		return WideJ{}, ErrShape
	}
	return AddWideJ(ProductWide(value.Jm2, area), WideJFromInt64(value.RemJ))
}

func EnergyProduct(a, b, area int64) (Energy, error) {
	return EnergyFromWideJ(ProductWide(a, b), area)
}

func AddEnergy(left, right Energy, area int64) (Energy, error) {
	a, err := WideJFromEnergy(left, area)
	if err != nil {
		return Energy{}, err
	}
	b, err := WideJFromEnergy(right, area)
	if err != nil {
		return Energy{}, err
	}
	sum, err := AddWideJ(a, b)
	if err != nil {
		return Energy{}, err
	}
	return EnergyFromWideJ(sum, area)
}

// MassFromEnergy converts a nonnegative budget into whole kilograms at a
// positive cost in joules per kilogram.
func MassFromEnergy(energy Energy, factor, area int64) (int64, error) {
	if energy.Jm2 < 0 || factor <= 0 {
		return 0, ErrShape
	}
	value, err := WideJFromEnergy(energy, area)
	if err != nil {
		return 0, err
	}
	q, _, err := DivWide(value, factor)
	return q, err
}
