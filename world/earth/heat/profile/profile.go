// Package profile supplies explicit orbital and trace-gas boundary conditions.
// Selecting a Config changes the computed orbit. Trace-gas radiative forcing is
// diagnostic only in the current prescribed-climate recipe; CO2 feeds vegetation.
package profile

import (
	"fmt"
	"math"
)

const (
	DaysPerYear = 365
	// PMIP4's 365-day convention: March 21 at noon, Jan 1 midnight = day 0.
	VernalEquinoxDay = 79.5
	PMIPSolarWPerM2  = 1360.747

	lgmEccentricity    = 0.018994
	lgmObliquityDeg    = 22.949
	lgmSolarPerihelion = 114.42 + 180
	legacySolarWPerM2  = 1361 // IAU 2015 Resolution B3, W/m² at nominal 1 au.

	LGMSource                  = "https://pmip4.lsce.ipsl.fr/doku.php/exp_design:lgm"
	PISource                   = "https://doi.org/10.5194/gmd-10-3979-2017"
	GasSource                  = "https://doi.org/10.1002/2016GL071930"
	GasRadiationDiagnosticOnly = "diagnostic-only"
)

// Orbit uses the apparent geocentric solar longitude of perihelion, not the
// heliocentric angle in the PMIP table's "perihelion minus 180 degrees" column.
type Orbit struct {
	Eccentricity       float64 `json:"eccentricity"`
	ObliquityDeg       float64 `json:"obliquity_deg"`
	SolarPerihelionDeg float64 `json:"solar_perihelion_deg"`
	VernalEquinoxDay   float64 `json:"vernal_equinox_day"`
	SolarWPerM2AtAU    float64 `json:"solar_w_m2_at_au"`
}

// Gases stores decimal protocol values exactly; the three scales differ only
// in ppm versus ppb, not in the milli prefix. CO2MilliPPM goes to vegetation.
type Gases struct {
	CO2MilliPPM int32 `json:"co2_milli_ppm"`
	CH4MilliPPB int32 `json:"ch4_milli_ppb"`
	N2OMilliPPB int32 `json:"n2o_milli_ppb"`
}

// Config is a value so callers can retain its exact inputs in their recipe.
// It is not a transient trajectory or a claim to reconstruct annual weather.
type Config struct {
	ID               string `json:"id"`
	Source           string `json:"source"`
	Orbit            Orbit  `json:"orbit"`
	Gases            Gases  `json:"gases"`
	GasRadiationMode string `json:"gas_radiation_mode"`
}

func PMIP4LGM() Config {
	return Config{
		ID: "pmip4-lgm-21ka-protocol-v1", Source: LGMSource,
		Orbit: Orbit{Eccentricity: lgmEccentricity, ObliquityDeg: lgmObliquityDeg, SolarPerihelionDeg: lgmSolarPerihelion,
			VernalEquinoxDay: VernalEquinoxDay, SolarWPerM2AtAU: PMIPSolarWPerM2},
		Gases:            Gases{CO2MilliPPM: 190_000, CH4MilliPPB: 375_000, N2OMilliPPB: 200_000},
		GasRadiationMode: GasRadiationDiagnosticOnly,
	}
}

// PMIP4PI retains the rounded values printed in Otto-Bliesner et al. (2017),
// Table 1. It does not label them as the unrounded CMIP6 concentration series.
func PMIP4PI() Config {
	return Config{
		ID: "pmip4-pi1850-protocol-rounded-v1", Source: PISource,
		Orbit: Orbit{Eccentricity: 0.016764, ObliquityDeg: 23.459, SolarPerihelionDeg: 280.33,
			VernalEquinoxDay: VernalEquinoxDay, SolarWPerM2AtAU: PMIPSolarWPerM2},
		Gases:            Gases{CO2MilliPPM: 284_300, CH4MilliPPB: 808_200, N2OMilliPPB: 273_000},
		GasRadiationMode: GasRadiationDiagnosticOnly,
	}
}

// LegacyLGM reproduces V1's orbit constants, whose nominal IAU solar constant
// was 1361 W/m². Its gases were metadata only in V1; this factory does not
// retroactively activate gas forcing in that recipe.
func LegacyLGM() Config {
	c := PMIP4LGM()
	c.ID = "legacy-lgm-iau1361-v1"
	c.Orbit.SolarWPerM2AtAU = legacySolarWPerM2
	return c
}

func (c Config) Validate() error {
	if c.ID == "" || c.Source == "" {
		return fmt.Errorf("profile requires an explicit identity and source")
	}
	if c.GasRadiationMode != GasRadiationDiagnosticOnly {
		return fmt.Errorf("this prescribed-climate recipe supports diagnostic-only gas radiation")
	}
	if err := c.Orbit.Validate(); err != nil {
		return err
	}
	return c.Gases.Validate()
}

func (o Orbit) Validate() error {
	const maxEccentricity = 0.9999
	if !finite(o.Eccentricity) || o.Eccentricity < 0 || o.Eccentricity > maxEccentricity {
		return fmt.Errorf("invalid orbital eccentricity: %g (expected 0 to %g)", o.Eccentricity, maxEccentricity)
	}
	if !finite(o.ObliquityDeg) || o.ObliquityDeg < 0 || o.ObliquityDeg >= 90 ||
		!finite(o.SolarPerihelionDeg) || o.SolarPerihelionDeg < 0 || o.SolarPerihelionDeg >= 360 ||
		!finite(o.VernalEquinoxDay) || o.VernalEquinoxDay < 0 || o.VernalEquinoxDay >= DaysPerYear ||
		!finite(o.SolarWPerM2AtAU) || o.SolarWPerM2AtAU <= 0 || o.SolarWPerM2AtAU > 2000 {
		return fmt.Errorf("invalid orbital parameters")
	}
	return nil
}

// Validate checks the published applicability domain of the Etminan et al.
// (2016) fit, rather than silently extrapolating trace-gas forcing.
func (g Gases) Validate() error {
	if g.CO2MilliPPM < 180_000 || g.CO2MilliPPM > 2_000_000 ||
		g.CH4MilliPPB < 340_000 || g.CH4MilliPPB > 3_500_000 ||
		g.N2OMilliPPB < 200_000 || g.N2OMilliPPB > 525_000 {
		return fmt.Errorf("gas concentrations outside the Etminan 2016 fit domain")
	}
	return nil
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
