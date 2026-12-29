package main

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/origin-realm/origin/world/solar/star"
)

func printPepComparison(w io.Writer, asJSON bool) error {
	report, err := star.CompareB23Pep()
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(w).Encode(report)
	}
	_, err = fmt.Fprintf(w, `Solar pep comparison on a fixed profile (model predictions, not observations)
Reference: %s (%d radial points)
Scope: %s
Flux unit: %s
B23 pp: %.9g
B23 pep: %.9g
SF-III Eq. 20: %.9g
Bahcall-May (1969) Eq. 32: %.9g
Bahcall-May (1969) Eq. 30: %.9g
SF-III Eq. 20 with only the bracket swapped (sensitivity): %.9g
Strict range 10 < T6 < 16 (T6 = T / 10^6 K; no renormalization):
  Fraction of full-profile pp weight in range: %.9g
  SF-III Eq. 20 contribution in range: %.9g %s
`, report.Reference, report.Points, report.Scope, report.Unit, report.PP, report.B23Pep,
		report.SFIII20, report.BM6932, report.BM6930, report.BracketSwap, report.PPWeightInRange,
		report.SFIII20InRange, report.Unit)
	return err
}
