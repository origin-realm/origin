// Package sf3 reads the licensed Herrera & Serenelli reference data.
// No model profiles, fluxes or inversions enter the stellar equations.
package sf3

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

//go:embed data/SF3_S-factors.dat
var factors string

// Factor returns a Taylor series in keV barn, barn, barn/keV. For
// unavailable derivatives the expansion stops at the last known term;
// this is not an assertion that the physical derivative is zero.
func Factor(id string) (s, d, dd float64) {
	for _, line := range strings.Split(factors, "\n") {
		f := strings.Fields(line)
		if len(f) != 8 || f[1] != id {
			continue
		}
		vals := [3]float64{}
		for j, field := range f[2:5] {
			if field == "NA" && j > 0 {
				break
			}
			v, err := strconv.ParseFloat(field, 64)
			if err != nil {
				panic(fmt.Sprintf("bad embedded SF-III coefficient %s: %v", id, err))
			}
			vals[j] = v
		}
		return vals[0] * 1000, vals[1], vals[2] / 1000
	}
	panic("missing embedded SF-III factor " + id)
}
