package orbit

// Row compares one quantity at the final epoch with a published benchmark.
// Subtract Model−Reference for the residual; angular differences are circular.
type Row struct {
	Name      string  `json:"name"`
	Unit      string  `json:"unit"`
	Model     float64 `json:"model"`
	Reference float64 `json:"reference"`
	Source    string  `json:"source"`
}

// Compare returns the independent reference comparisons at the final epoch.
// Before then it returns nil; the reference numbers never affect integration.
func Compare(s State) []Row {
	if s.Step != Steps || !s.valid() {
		return nil
	}
	r := Elements(s)
	const (
		la2004 = "La2004, interpolated to -20.973028 kyr from J2000"
		la2010 = "La2010a, interpolated to -20.973028 kyr from J2000"
		pmip4  = "PMIP4 LGM protocol (21 ka BP)"
	)
	return []Row{
		{"eccentricity", "1", r.Eccentricity, 0.018839939806142, la2004},
		{"obliquity", "deg", r.ObliquityDeg, 22.9685820398154, la2004},
		{"perihelion", "deg", r.PerihelionDeg, 115.678116415399, la2004},
		{"eccentricity", "1", r.Eccentricity, 0.018839921380131, la2010},
		{"eccentricity", "1", r.Eccentricity, 0.018994, pmip4},
		{"obliquity", "deg", r.ObliquityDeg, 22.949, pmip4},
		{"perihelion", "deg", r.PerihelionDeg, 114.42, pmip4},
	}
}
